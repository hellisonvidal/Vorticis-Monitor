// Package sefaz implementa a comunicação com os webservices da SEFAZ / Ambiente
// Nacional (SOAP 1.2 + TLS mútuo com certificado ICP-Brasil A1).
package sefaz

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// Certificado é um e-CNPJ/e-CPF A1 carregado em memória.
type Certificado struct {
	TLS  tls.Certificate
	Leaf *x509.Certificate
	// Assinador é a chave privada: *rsa.PrivateKey (arquivo .pfx) ou a chave
	// guardada no repositório do Windows (assinatura feita pelo próprio Windows).
	Assinador crypto.Signer
	// Origem: "ARQUIVO" ou "REPOSITORIO".
	Origem string
	// Impressao é a impressão digital SHA-1 (thumbprint) do certificado.
	Impressao string
	CNPJ      string
	Titular   string
	Emissor   string
	Serial    string
	ValidoDe  time.Time
	Validade  time.Time
}

// oidCNPJ é o OtherName ICP-Brasil (2.16.76.1.3.3) que contém o CNPJ.
// oidCPF é o OtherName ICP-Brasil (2.16.76.1.3.1): DDMMAAAA (8) + CPF (11) + ...
var (
	oidCNPJ           = []byte{0x06, 0x05, 0x60, 0x4c, 0x01, 0x03, 0x03}
	oidCPF            = []byte{0x06, 0x05, 0x60, 0x4c, 0x01, 0x03, 0x01}
	reDigitos14       = regexp.MustCompile(`[0-9A-Z]{12}[0-9]{2}`)
	reDataCPF         = regexp.MustCompile(`[0-9]{8}([0-9]{11})`)
	errSemRepositorio = errors.New("o repositório de certificados do Windows só está disponível no Windows")
)

// CarregarPFX decodifica o arquivo .pfx/.p12 (DER, BER com comprimento indefinido
// ou via Crypt32 nativo no Windows).
func CarregarPFX(pfx []byte, senha string) (*Certificado, error) {
	key, leaf, cas, err := decodificarPFX(pfx, senha)
	if err != nil {
		if errors.Is(err, pkcs12.ErrIncorrectPassword) {
			return nil, errors.New("senha do certificado incorreta")
		}
		return nil, fmt.Errorf("não foi possível abrir o certificado: %w", err)
	}
	rk, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("chave privada do certificado não é RSA")
	}
	leaf, cas = alinharCertificadoChave(rk, leaf, cas)
	return montarCertificado(leaf, completarCadeia(leaf, cas), rk, "ARQUIVO"), nil
}

func decodificarPFX(pfx []byte, senha string) (any, *x509.Certificate, []*x509.Certificate, error) {
	key, leaf, cas, err := pkcs12.DecodeChain(pfx, senha)
	if err == nil {
		return key, leaf, cas, nil
	}
	// Tenta converter BER externo (comprimento indefinido / OCTET STRING construída) para DER.
	if der, berErr := ber2der(pfx); berErr == nil {
		if !bytes.Equal(der, pfx) {
			if k, l, c, e := pkcs12.DecodeChain(der, senha); e == nil {
				return k, l, c, nil
			} else {
				err = e
			}
		}
		// Alguns .pfx usam BER dentro de authSafe ou EncryptedContent [0] construído (0xA0 0x80).
		if norm, nErr := normalizarPFXInterno(der, senha); nErr == nil && !bytes.Equal(norm, der) {
			if k, l, c, e := pkcs12.DecodeChain(norm, senha); e == nil {
				return k, l, c, nil
			} else {
				err = e
			}
		}
	}
	// No Windows, usa o Crypt32 nativo (PFXImportCertStore em memória) como fallback:
	// suporta 100% dos formatos BER e algoritmos legados/modernos aceitos pelo Windows.
	if wk, wl, wc, werr := importarPFXWindows(pfx, senha); werr == nil {
		return wk, wl, wc, nil
	} else if !errors.Is(werr, errSemRepositorio) {
		if errors.Is(werr, pkcs12.ErrIncorrectPassword) {
			return nil, nil, nil, pkcs12.ErrIncorrectPassword
		}
		err = werr
	}
	return nil, nil, nil, err
}

// alinharCertificadoChave garante que leaf corresponde à chave privada quando o
// arquivo .pfx traz certificados da cadeia antes do certificado do titular.
func alinharCertificadoChave(rk *rsa.PrivateKey, leaf *x509.Certificate, cas []*x509.Certificate) (*x509.Certificate, []*x509.Certificate) {
	if pub, ok := leaf.PublicKey.(*rsa.PublicKey); ok && pub.Equal(&rk.PublicKey) {
		return leaf, cas
	}
	for i, c := range cas {
		if pub, ok := c.PublicKey.(*rsa.PublicKey); ok && pub.Equal(&rk.PublicKey) {
			out := make([]*x509.Certificate, 0, len(cas))
			out = append(out, leaf)
			out = append(out, cas[:i]...)
			out = append(out, cas[i+1:]...)
			return c, out
		}
	}
	return leaf, cas
}

func montarCertificado(leaf *x509.Certificate, chain [][]byte, chave crypto.Signer, origem string) *Certificado {
	return &Certificado{
		TLS:  tls.Certificate{Certificate: chain, PrivateKey: chave, Leaf: leaf},
		Leaf: leaf, Assinador: chave, Origem: origem, Impressao: Impressao(leaf.Raw),
		Titular: leaf.Subject.CommonName, Emissor: leaf.Issuer.CommonName, CNPJ: extrairCNPJ(leaf),
		Serial: leaf.SerialNumber.Text(16), ValidoDe: leaf.NotBefore, Validade: leaf.NotAfter,
	}
}

// Impressao devolve o thumbprint SHA-1 (hexadecimal maiúsculo) do certificado DER.
func Impressao(der []byte) string {
	h := sha1.Sum(der)
	return strings.ToUpper(hex.EncodeToString(h[:]))
}

// CertRepositorio descreve um certificado instalado no Windows (Pessoal do usuário).
type CertRepositorio struct {
	Impressao string    `json:"impressao"`
	Titular   string    `json:"titular"`
	CNPJ      string    `json:"cnpj"`
	Emissor   string    `json:"emissor"`
	ValidoDe  time.Time `json:"valido_de"`
	Validade  time.Time `json:"valido_ate"`
	Valido    bool      `json:"valido"`
}

func limparDocCert(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func soDigitosCert(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func extrairCNPJ(c *x509.Certificate) string {
	for _, ext := range c.Extensions {
		if ext.Id.String() == "2.5.29.17" {
			if i := bytes.Index(ext.Value, oidCNPJ); i >= 0 {
				if m := reDigitos14.Find(ext.Value[i:]); m != nil {
					return string(m)
				}
			}
			if i := bytes.Index(ext.Value, oidCPF); i >= 0 {
				if m := reDataCPF.FindSubmatch(ext.Value[i:]); len(m) == 2 {
					return string(m[1])
				}
			}
		}
	}
	// Padrão do CN ICP-Brasil: "RAZAO SOCIAL:12345678000199" ou "NOME:12345678901"
	if p := strings.LastIndex(c.Subject.CommonName, ":"); p >= 0 {
		raw := strings.TrimSpace(c.Subject.CommonName[p+1:])
		if d := soDigitosCert(raw); len(d) == 11 {
			return d
		}
		if d := limparDocCert(raw); len(d) == 14 {
			return d
		}
	}
	// Fallback: alguns certificados ICP-Brasil trazem o CPF/CNPJ em Subject.SerialNumber.
	if c.Subject.SerialNumber != "" {
		if d := soDigitosCert(c.Subject.SerialNumber); len(d) == 11 {
			return d
		}
		if d := limparDocCert(c.Subject.SerialNumber); len(d) == 14 {
			return d
		}
	}
	return ""
}

// Valido indica se o certificado está dentro da validade.
func (c *Certificado) Valido() bool {
	n := time.Now()
	return n.After(c.ValidoDe) && n.Before(c.Validade)
}
