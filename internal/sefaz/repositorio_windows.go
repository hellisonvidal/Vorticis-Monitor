//go:build windows

package sefaz

import (
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"software.sslmate.com/src/go-pkcs12"
)

// Acesso aos repositórios "Pessoal" (CurrentUser\My e LocalMachine\My) do Windows.
// Certificados A1 instalados com chave exportável são copiados para o cofre do
// monitor como .pfx; os demais (não exportáveis ou A3/token) continuam no Windows
// e as assinaturas (TLS e XML) são feitas pela API nativa (CNG ou CryptoAPI/CSP),
// sem expor a chave privada.

var (
	modCrypt32           = windows.NewLazySystemDLL("crypt32.dll")
	procPFXExport        = modCrypt32.NewProc("PFXExportCertStoreEx")
	procPFXImport        = modCrypt32.NewProc("PFXImportCertStore")
	procCertGetProp      = modCrypt32.NewProc("CertGetCertificateContextProperty")
	modNCrypt            = windows.NewLazySystemDLL("ncrypt.dll")
	procNCryptSignHash   = modNCrypt.NewProc("NCryptSignHash")
	procNCryptExportKey  = modNCrypt.NewProc("NCryptExportKey")
	procNCryptFreeObject = modNCrypt.NewProc("NCryptFreeObject")
	modAdvapi32          = windows.NewLazySystemDLL("advapi32.dll")
	procCryptGetUserKey  = modAdvapi32.NewProc("CryptGetUserKey")
	procCryptExportKey   = modAdvapi32.NewProc("CryptExportKey")
	procCryptDestroyKey  = modAdvapi32.NewProc("CryptDestroyKey")
	procCryptReleaseCtx  = modAdvapi32.NewProc("CryptReleaseContext")
	procCryptCreateHash  = modAdvapi32.NewProc("CryptCreateHash")
	procCryptSetHashPar  = modAdvapi32.NewProc("CryptSetHashParam")
	procCryptSignHash    = modAdvapi32.NewProc("CryptSignHashW")
	procCryptDestroyHash = modAdvapi32.NewProc("CryptDestroyHash")
)

const (
	exportPrivateKeys       = 0x0004
	reportNoPrivateKey      = 0x0001
	reportNotAbleToExport   = 0x0002
	cryptExportable         = 0x00000001
	cryptUserKeyset         = 0x00001000
	pkcs12NoPersistKey      = 0x00008000
	certCloseStoreForce     = 0x00000001
	certStoreReadOnly       = 0x00008000
	certStoreOpenExisting   = 0x00004000
	certSystemCurrentUser   = 0x00010000
	certSystemLocalMachine  = 0x00020000
	certKeyProvHandlePropID = 1
	certKeyProvInfoPropID   = 2
	certKeyContextPropID    = 5
	certNCryptKeyHandleProp = 78
	certNCryptKeySpec       = 0xFFFFFFFF
	privateKeyBlobType      = 0x07
	hpHashVal               = 0x0002
	calgSHA1                = 0x00008004
	calgSHA256              = 0x0000800C
	calgSHA384              = 0x0000800D
	calgSHA512              = 0x0000800E
	bcryptPadPKCS1          = 0x00000002
	bcryptPadPSS            = 0x00000008
	ntePermDenied           = 0x80090010
	nteNotSupported         = 0x80090029
	scardWUserCancelled     = 0x8010006E
	errCanceladoPeloUsuario = 0x800704C7
	errInvalidPassword      = 86 // ERROR_INVALID_PASSWORD
)

type certEncontrado struct {
	ctx  *windows.CertContext
	leaf *x509.Certificate
}

func abrirLojaPessoal(localMachine bool) (windows.Handle, error) {
	my, _ := windows.UTF16PtrFromString("MY")
	loc := uint32(certSystemCurrentUser)
	if localMachine {
		loc = certSystemLocalMachine
	}
	flags := loc | certStoreReadOnly | certStoreOpenExisting
	st, err := windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM, 0, 0, flags, uintptr(unsafe.Pointer(my)))
	if err == nil {
		return st, nil
	}
	if !localMachine {
		return windows.CertOpenSystemStore(0, my)
	}
	return 0, err
}

// percorrer visita os certificados dos repositórios Pessoal do Usuário Atual e
// da Máquina Local (sem duplicatas por thumbprint); parar=true encerra mantendo
// uma cópia do contexto atual (o chamador libera com CertFreeCertificateContext).
func percorrer(f func(ctx *windows.CertContext, leaf *x509.Certificate) (parar bool)) (*certEncontrado, error) {
	vistos := map[string]bool{}
	var primeiroErr error
	abriuAlguma := false
	for _, lm := range []bool{false, true} {
		st, err := abrirLojaPessoal(lm)
		if err != nil {
			if primeiroErr == nil {
				primeiroErr = err
			}
			continue
		}
		abriuAlguma = true
		var ctx *windows.CertContext
		for {
			ctx, _ = windows.CertEnumCertificatesInStore(st, ctx)
			if ctx == nil {
				break
			}
			der := make([]byte, ctx.Length)
			copy(der, unsafe.Slice(ctx.EncodedCert, ctx.Length))
			leaf, err := x509.ParseCertificate(der)
			if err != nil {
				continue
			}
			imp := Impressao(leaf.Raw)
			if vistos[imp] {
				continue
			}
			vistos[imp] = true
			if f(ctx, leaf) {
				dup := windows.CertDuplicateCertificateContext(ctx)
				windows.CertFreeCertificateContext(ctx)
				windows.CertCloseStore(st, 0)
				return &certEncontrado{ctx: dup, leaf: leaf}, nil
			}
		}
		windows.CertCloseStore(st, 0)
	}
	if !abriuAlguma && primeiroErr != nil {
		return nil, fmt.Errorf("não foi possível abrir os certificados do Windows: %w", primeiroErr)
	}
	return nil, nil
}

func temChavePrivada(ctx *windows.CertContext) bool {
	for _, prop := range []uintptr{certKeyProvInfoPropID, certNCryptKeyHandleProp, certKeyContextPropID, certKeyProvHandlePropID} {
		var sz uint32
		r, _, _ := procCertGetProp.Call(uintptr(unsafe.Pointer(ctx)), prop, 0, uintptr(unsafe.Pointer(&sz)))
		if r != 0 && sz > 0 {
			return true
		}
	}
	return false
}

func ehCertificadoCliente(leaf *x509.Certificate) bool {
	if leaf.IsCA {
		return false
	}
	for _, eku := range leaf.ExtKeyUsage {
		if eku == x509.ExtKeyUsageClientAuth || eku == x509.ExtKeyUsageAny {
			return true
		}
	}
	if leaf.KeyUsage == 0 || leaf.KeyUsage&x509.KeyUsageDigitalSignature != 0 {
		emissor := strings.ToUpper(leaf.Issuer.CommonName + " " + strings.Join(leaf.Issuer.Organization, " "))
		if strings.Contains(emissor, "ICP-BRASIL") || strings.Contains(emissor, "AC ") || strings.Contains(emissor, "SERASA") || strings.Contains(emissor, "CERTISIGN") || strings.Contains(emissor, "SOLUTI") || strings.Contains(emissor, "VALID") || strings.Contains(emissor, "SAFEWEB") {
			return true
		}
	}
	return false
}

// ListarRepositorio lista os certificados digitais (e-CNPJ, e-CPF e demais
// certificados de cliente com chave privada) instalados no Windows (Usuário Atual
// e Máquina Local).
func ListarRepositorio() ([]CertRepositorio, error) {
	type item struct {
		cert     CertRepositorio
		comChave bool
	}
	var lista []item
	agora := time.Now()
	_, err := percorrer(func(ctx *windows.CertContext, leaf *x509.Certificate) bool {
		if leaf.IsCA {
			return false
		}
		doc := extrairCNPJ(leaf)
		comChave := temChavePrivada(ctx)
		if len(doc) != 14 && len(doc) != 11 && !(comChave && ehCertificadoCliente(leaf)) {
			return false
		}
		lista = append(lista, item{
			cert: CertRepositorio{
				Impressao: Impressao(leaf.Raw),
				Titular:   leaf.Subject.CommonName,
				CNPJ:      doc,
				Emissor:   leaf.Issuer.CommonName,
				ValidoDe:  leaf.NotBefore,
				Validade:  leaf.NotAfter,
				Valido:    agora.After(leaf.NotBefore) && agora.Before(leaf.NotAfter),
			},
			comChave: comChave,
		})
		return false
	})
	sort.Slice(lista, func(i, j int) bool {
		if lista[i].cert.Valido != lista[j].cert.Valido {
			return lista[i].cert.Valido
		}
		if lista[i].comChave != lista[j].comChave {
			return lista[i].comChave
		}
		return lista[i].cert.Validade.After(lista[j].cert.Validade)
	})
	out := make([]CertRepositorio, len(lista))
	for i, it := range lista {
		out[i] = it.cert
	}
	return out, err
}

func achar(impressao string) (*certEncontrado, error) {
	impressao = strings.ToUpper(strings.ReplaceAll(impressao, " ", ""))
	c, err := percorrer(func(_ *windows.CertContext, leaf *x509.Certificate) bool { return Impressao(leaf.Raw) == impressao })
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("certificado não encontrado no Windows (foi removido ou instalado em outro usuário)")
	}
	return c, nil
}

// ExportarRepositorio exporta certificado + chave para .pfx protegido por senha.
// Falha quando a chave foi instalada como "não exportável".
func ExportarRepositorio(impressao, senha string) ([]byte, error) {
	c, err := achar(impressao)
	if err != nil {
		return nil, err
	}
	defer windows.CertFreeCertificateContext(c.ctx)
	mem, err := windows.CertOpenStore(windows.CERT_STORE_PROV_MEMORY, 0, 0, 0, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CertCloseStore(mem, 0)
	if err := windows.CertAddCertificateContextToStore(mem, c.ctx, windows.CERT_STORE_ADD_ALWAYS, nil); err != nil {
		return nil, err
	}
	pw, _ := windows.UTF16PtrFromString(senha)
	var blob windows.CryptDataBlob
	flags := uintptr(exportPrivateKeys | reportNoPrivateKey | reportNotAbleToExport)
	if r, _, e := procPFXExport.Call(uintptr(mem), uintptr(unsafe.Pointer(&blob)), uintptr(unsafe.Pointer(pw)), 0, flags); r == 0 {
		return nil, fmt.Errorf("chave privada não exportável: %v", e)
	}
	buf := make([]byte, blob.Size)
	blob.Data = &buf[0]
	if r, _, e := procPFXExport.Call(uintptr(mem), uintptr(unsafe.Pointer(&blob)), uintptr(unsafe.Pointer(pw)), 0, flags); r == 0 {
		return nil, fmt.Errorf("chave privada não exportável: %v", e)
	}
	return buf[:blob.Size], nil
}

// CarregarRepositorio usa o certificado instalado sem exportar a chave (CNG ou CryptoAPI/CSP).
func CarregarRepositorio(impressao string) (*Certificado, error) {
	c, err := achar(impressao)
	if err != nil {
		return nil, err
	}
	defer windows.CertFreeCertificateContext(c.ctx)
	var h windows.Handle
	var spec uint32
	var liberar bool
	flags := uint32(windows.CRYPT_ACQUIRE_ALLOW_NCRYPT_KEY_FLAG | windows.CRYPT_ACQUIRE_PREFER_NCRYPT_KEY_FLAG)
	err = windows.CryptAcquireCertificatePrivateKey(c.ctx, flags, nil, &h, &spec, &liberar)
	if err != nil {
		return nil, fmt.Errorf("não foi possível acessar a chave privada do certificado instalado (%v). Verifique se o token/cartão está conectado ou inclua o arquivo .pfx", err)
	}
	pub, ok := c.leaf.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("chave do certificado não é RSA")
	}
	var extras []*x509.Certificate
	if cadeias, err := c.leaf.Verify(x509.VerifyOptions{KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err == nil && len(cadeias) > 0 {
		extras = cadeias[0][1:]
	}
	var assinador crypto.Signer
	if spec == certNCryptKeySpec {
		assinador = &assinadorCNG{h: h, pub: pub}
	} else {
		assinador = &assinadorCAPI{h: h, spec: spec, pub: pub}
	}
	return montarCertificado(c.leaf, completarCadeia(c.leaf, extras), assinador, "REPOSITORIO"), nil
}

// importarPFXWindows abre um .pfx/.p12 usando o próprio Crypt32 do Windows
// (PFXImportCertStore em memória, sem gravar a chave no disco) como fallback
// para arquivos com BER complexo ou algoritmos não cobertos pelo go-pkcs12.
func importarPFXWindows(pfx []byte, senha string) (*rsa.PrivateKey, *x509.Certificate, []*x509.Certificate, error) {
	if len(pfx) == 0 {
		return nil, nil, nil, errors.New("arquivo .pfx vazio")
	}
	blob := windows.CryptDataBlob{Size: uint32(len(pfx)), Data: &pfx[0]}
	pw, err := windows.UTF16PtrFromString(senha)
	if err != nil {
		return nil, nil, nil, err
	}
	hStore, _, callErr := procPFXImport.Call(
		uintptr(unsafe.Pointer(&blob)),
		uintptr(unsafe.Pointer(pw)),
		uintptr(cryptExportable|pkcs12NoPersistKey),
	)
	runtime.KeepAlive(pfx)
	runtime.KeepAlive(pw)
	if hStore == 0 {
		if errno, ok := callErr.(windows.Errno); ok && errno == errInvalidPassword {
			return nil, nil, nil, pkcs12.ErrIncorrectPassword
		}
		// Alguns ambientes antigos não aceitam PKCS12_NO_PERSIST_KEY.
		hStore, _, callErr = procPFXImport.Call(
			uintptr(unsafe.Pointer(&blob)),
			uintptr(unsafe.Pointer(pw)),
			uintptr(cryptExportable|cryptUserKeyset),
		)
		runtime.KeepAlive(pfx)
		runtime.KeepAlive(pw)
		if hStore == 0 {
			if errno, ok := callErr.(windows.Errno); ok && errno == errInvalidPassword {
				return nil, nil, nil, pkcs12.ErrIncorrectPassword
			}
			return nil, nil, nil, fmt.Errorf("Windows PFXImportCertStore: %v", callErr)
		}
	}
	st := windows.Handle(hStore)
	defer windows.CertCloseStore(st, certCloseStoreForce)

	var (
		rk   *rsa.PrivateKey
		leaf *x509.Certificate
		cas  []*x509.Certificate
		ctx  *windows.CertContext
	)
	for {
		ctx, _ = windows.CertEnumCertificatesInStore(st, ctx)
		if ctx == nil {
			break
		}
		der := make([]byte, ctx.Length)
		copy(der, unsafe.Slice(ctx.EncodedCert, ctx.Length))
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			continue
		}
		if rk == nil && temChavePrivada(ctx) {
			if k, kerr := exportarChaveContexto(ctx); kerr == nil {
				rk, leaf = k, cert
				continue
			}
		}
		cas = append(cas, cert)
	}
	if rk == nil || leaf == nil {
		return nil, nil, nil, errors.New("não foi possível extrair a chave privada RSA do arquivo .pfx no Windows")
	}
	return rk, leaf, cas, nil
}

func exportarChaveContexto(ctx *windows.CertContext) (*rsa.PrivateKey, error) {
	var h windows.Handle
	var spec uint32
	var liberar bool
	flags := uint32(windows.CRYPT_ACQUIRE_ALLOW_NCRYPT_KEY_FLAG | windows.CRYPT_ACQUIRE_PREFER_NCRYPT_KEY_FLAG)
	if err := windows.CryptAcquireCertificatePrivateKey(ctx, flags, nil, &h, &spec, &liberar); err != nil {
		return nil, err
	}
	if spec == certNCryptKeySpec {
		if liberar {
			defer procNCryptFreeObject.Call(uintptr(h))
		}
		for _, tipo := range []string{"RSAFULLPRIVATEBLOB", "RSAPRIVATEBLOB"} {
			tp, _ := windows.UTF16PtrFromString(tipo)
			var sz uint32
			r, _, _ := procNCryptExportKey.Call(uintptr(h), 0, uintptr(unsafe.Pointer(tp)), 0, 0, 0, uintptr(unsafe.Pointer(&sz)), 0)
			if r != 0 || sz == 0 {
				continue
			}
			buf := make([]byte, sz)
			r, _, _ = procNCryptExportKey.Call(uintptr(h), 0, uintptr(unsafe.Pointer(tp)), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(sz), uintptr(unsafe.Pointer(&sz)), 0)
			runtime.KeepAlive(tp)
			if r == 0 {
				if k, err := parseBcryptRSABlob(buf[:sz]); err == nil {
					return k, nil
				}
			}
		}
		return nil, errors.New("falha ao exportar chave CNG do .pfx")
	}
	if liberar {
		defer procCryptReleaseCtx.Call(uintptr(h), 0)
	}
	var hKey uintptr
	if r, _, e := procCryptGetUserKey.Call(uintptr(h), uintptr(spec), uintptr(unsafe.Pointer(&hKey))); r == 0 {
		return nil, fmt.Errorf("CryptGetUserKey: %v", e)
	}
	defer procCryptDestroyKey.Call(hKey)
	var sz uint32
	if r, _, e := procCryptExportKey.Call(hKey, 0, privateKeyBlobType, 0, 0, uintptr(unsafe.Pointer(&sz))); r == 0 || sz == 0 {
		return nil, fmt.Errorf("CryptExportKey: %v", e)
	}
	buf := make([]byte, sz)
	if r, _, e := procCryptExportKey.Call(hKey, 0, privateKeyBlobType, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz))); r == 0 {
		return nil, fmt.Errorf("CryptExportKey: %v", e)
	}
	return parseCapiRSABlob(buf[:sz])
}

// assinadorCNG implementa crypto.Signer com NCryptSignHash.
type assinadorCNG struct {
	h   windows.Handle
	pub *rsa.PublicKey
}

type bcryptPKCS1Padding struct{ alg *uint16 }
type bcryptPSSPadding struct {
	alg  *uint16
	salt uint32
}

func (a *assinadorCNG) Public() crypto.PublicKey { return a.pub }

func (a *assinadorCNG) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	nomes := map[crypto.Hash]string{crypto.SHA1: "SHA1", crypto.SHA256: "SHA256", crypto.SHA384: "SHA384", crypto.SHA512: "SHA512"}
	nome, ok := nomes[opts.HashFunc()]
	if !ok {
		return nil, fmt.Errorf("algoritmo de hash %v não suportado", opts.HashFunc())
	}
	alg, _ := windows.UTF16PtrFromString(nome)
	var pad unsafe.Pointer
	var flags uintptr
	pkcs := bcryptPKCS1Padding{alg: alg}
	pss := bcryptPSSPadding{alg: alg}
	if o, ok := opts.(*rsa.PSSOptions); ok {
		pss.salt = uint32(opts.HashFunc().Size())
		if o.SaltLength > 0 {
			pss.salt = uint32(o.SaltLength)
		}
		pad, flags = unsafe.Pointer(&pss), bcryptPadPSS
	} else {
		pad, flags = unsafe.Pointer(&pkcs), bcryptPadPKCS1
	}
	var n uint32
	sig := make([]byte, a.pub.Size())
	r, _, _ := procNCryptSignHash.Call(uintptr(a.h), uintptr(pad), uintptr(unsafe.Pointer(&digest[0])), uintptr(len(digest)),
		uintptr(unsafe.Pointer(&sig[0])), uintptr(len(sig)), uintptr(unsafe.Pointer(&n)), flags)
	runtime.KeepAlive(alg)
	runtime.KeepAlive(&pkcs)
	runtime.KeepAlive(&pss)
	if r != 0 {
		switch uint32(r) {
		case scardWUserCancelled, errCanceladoPeloUsuario:
			return nil, errors.New("assinatura cancelada pelo usuário")
		case ntePermDenied:
			return nil, errors.New("o Windows negou o uso da chave privada do certificado")
		case nteNotSupported:
			return nil, errors.New("o provedor da chave não suporta esta assinatura — inclua o certificado pelo arquivo .pfx")
		}
		return nil, fmt.Errorf("falha ao assinar com o certificado do Windows (0x%08X)", uint32(r))
	}
	return sig[:n], nil
}

// assinadorCAPI implementa crypto.Signer usando CryptoAPI (CSP legado / tokens A3).
type assinadorCAPI struct {
	h    windows.Handle
	spec uint32
	pub  *rsa.PublicKey
}

func (a *assinadorCAPI) Public() crypto.PublicKey { return a.pub }

func (a *assinadorCAPI) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if _, isPSS := opts.(*rsa.PSSOptions); isPSS {
		// Prefixo "tls:" faz transportes.Do trocar automaticamente de TLS 1.3 para TLS 1.2 (PKCS#1).
		return nil, errors.New("tls: provedor CryptoAPI do certificado requer TLS 1.2 (PKCS#1)")
	}
	algs := map[crypto.Hash]uintptr{
		crypto.SHA1:   calgSHA1,
		crypto.SHA256: calgSHA256,
		crypto.SHA384: calgSHA384,
		crypto.SHA512: calgSHA512,
	}
	algID, ok := algs[opts.HashFunc()]
	if !ok {
		return nil, fmt.Errorf("algoritmo de hash %v não suportado no CryptoAPI", opts.HashFunc())
	}
	var hHash uintptr
	if r, _, e := procCryptCreateHash.Call(uintptr(a.h), algID, 0, 0, uintptr(unsafe.Pointer(&hHash))); r == 0 {
		return nil, fmt.Errorf("falha ao iniciar hash no Windows: %v", e)
	}
	defer procCryptDestroyHash.Call(hHash)
	if r, _, e := procCryptSetHashPar.Call(hHash, hpHashVal, uintptr(unsafe.Pointer(&digest[0])), 0); r == 0 {
		return nil, fmt.Errorf("falha ao definir digest no Windows: %v", e)
	}
	var n uint32
	if r, _, e := procCryptSignHash.Call(hHash, uintptr(a.spec), 0, 0, 0, uintptr(unsafe.Pointer(&n))); r == 0 || n == 0 {
		return nil, fmt.Errorf("falha ao assinar com o certificado do Windows: %v", e)
	}
	sig := make([]byte, n)
	if r, _, e := procCryptSignHash.Call(hHash, uintptr(a.spec), 0, 0, uintptr(unsafe.Pointer(&sig[0])), uintptr(unsafe.Pointer(&n))); r == 0 {
		return nil, fmt.Errorf("falha ao assinar com o certificado do Windows: %v", e)
	}
	sig = sig[:n]
	// CryptoAPI devolve a assinatura RSA em little-endian; PKCS#1/TLS/XMLDSig usam big-endian.
	for i, j := 0, len(sig)-1; i < j; i, j = i+1, j-1 {
		sig[i], sig[j] = sig[j], sig[i]
	}
	return sig, nil
}
