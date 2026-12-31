package sefaz

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"math/big"
	"strings"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// derParaBERIndefinido reescreve um elemento ASN.1 DER construído (SEQUENCE/SET/
// context-specific) para usar comprimento indefinido BER (0x80 ... 0x00 0x00),
// e opcionalmente fragmenta o primeiro OCTET STRING em uma OCTET STRING construída (0x24 0x80).
func derParaBERIndefinido(der []byte, fragmentarOctet bool) []byte {
	var out bytes.Buffer
	rewrittenOctet := false
	var walk func(b []byte)
	walk = func(b []byte) {
		p := 0
		for p < len(b) {
			tagStart := p
			first := b[p]
			p++
			if first&0x1f == 0x1f {
				for b[p]&0x80 != 0 {
					p++
				}
				p++
			}
			tag := b[tagStart:p]
			lb := b[p]
			p++
			var l int
			if lb&0x80 == 0 {
				l = int(lb)
			} else {
				n := int(lb & 0x7f)
				for i := 0; i < n; i++ {
					l = (l << 8) | int(b[p])
					p++
				}
			}
			val := b[p : p+l]
			p += l
			if first&0x20 != 0 {
				out.Write(tag)
				out.WriteByte(0x80)
				walk(val)
				out.Write([]byte{0x00, 0x00})
			} else if fragmentarOctet && !rewrittenOctet && first == 0x04 && len(val) > 8 {
				rewrittenOctet = true
				mid := len(val) / 2
				out.Write([]byte{0x24, 0x80})
				out.WriteByte(0x04)
				writeDERLength(&out, mid)
				out.Write(val[:mid])
				out.WriteByte(0x04)
				writeDERLength(&out, len(val)-mid)
				out.Write(val[mid:])
				out.Write([]byte{0x00, 0x00})
			} else {
				out.Write(tag)
				writeDERLength(&out, len(val))
				out.Write(val)
			}
		}
	}
	walk(der)
	return out.Bytes()
}

func gerarCertTeste(t *testing.T, cn string, sanExt *pkix.Extension) (*rsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	if sanExt != nil {
		tpl.ExtraExtensions = []pkix.Extension{*sanExt}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, cert
}

func TestCarregarPFXBERIndefinido(t *testing.T) {
	key, leaf := gerarCertTeste(t, "HELLISON DIEGO MOREIRA VIDAL:12345678901", nil)
	senha := "Cont@bil15"
	derPFX, err := pkcs12.Modern2023.Encode(key, leaf, nil, senha)
	if err != nil {
		t.Fatal(err)
	}

	// Caso 1: PFX externo em BER com comprimento indefinido e OCTET STRING construída.
	berPFX := derParaBERIndefinido(derPFX, true)
	if _, _, _, err := pkcs12.DecodeChain(berPFX, senha); err == nil || !strings.Contains(err.Error(), "indefinite length") {
		t.Fatalf("esperava erro de indefinite length no pkcs12.DecodeChain puro, obteve: %v", err)
	}
	cert, err := CarregarPFX(berPFX, senha)
	if err != nil {
		t.Fatalf("CarregarPFX falhou em BER externo: %v", err)
	}
	if cert.CNPJ != "12345678901" {
		t.Fatalf("CPF extraído = %q, esperado 12345678901", cert.CNPJ)
	}

	// Senha incorreta deve continuar falhando mesmo em BER.
	if _, err := CarregarPFX(berPFX, "errada"); err == nil {
		t.Fatal("senha incorreta deveria falhar em BER")
	}

	// Caso 2: AuthenticatedSafe interno também em BER com comprimento indefinido e MAC válido.
	var pdu p12PDU
	if _, err := asn1.Unmarshal(derPFX, &pdu); err != nil {
		t.Fatal(err)
	}
	var authSafe []byte
	if _, err := asn1.Unmarshal(pdu.AuthSafe.Content.Bytes, &authSafe); err != nil {
		t.Fatal(err)
	}
	berAuthSafe := derParaBERIndefinido(authSafe, false)
	oct, err := asn1.Marshal(berAuthSafe)
	if err != nil {
		t.Fatal(err)
	}
	pdu.AuthSafe.Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: oct}
	dig, err := calcularMacPKCS12(&pdu.MacData, berAuthSafe, bmpSenhaPKCS12(senha))
	if err != nil {
		t.Fatal(err)
	}
	pdu.MacData.Mac.Digest = dig
	nestedDER, err := asn1.Marshal(pdu)
	if err != nil {
		t.Fatal(err)
	}
	nestedBER := derParaBERIndefinido(nestedDER, true)
	cert2, err := CarregarPFX(nestedBER, senha)
	if err != nil {
		t.Fatalf("CarregarPFX falhou em BER aninhado: %v", err)
	}
	if cert2.Titular != leaf.Subject.CommonName {
		t.Fatalf("titular = %q", cert2.Titular)
	}
	if _, err := CarregarPFX(nestedBER, "errada"); err == nil {
		t.Fatal("senha incorreta deveria falhar em BER aninhado")
	}
}

func TestExtrairCPFPorOIDICPBrasil(t *testing.T) {
	// SAN com OtherName OID 2.16.76.1.3.1 contendo DDMMAAAA + CPF(11) + NIS + RG
	otherVal, _ := asn1.Marshal("15041988" + "98765432100" + "00000000000")
	otherName, _ := asn1.Marshal(struct {
		OID asn1.ObjectIdentifier
		Val asn1.RawValue `asn1:"tag:0,explicit"`
	}{
		OID: asn1.ObjectIdentifier{2, 16, 76, 1, 3, 1},
		Val: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: otherVal},
	})
	san, _ := asn1.Marshal([]asn1.RawValue{{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: otherName}})
	ext := pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: san}

	_, cert := gerarCertTeste(t, "REPRESENTANTE SEM DOIS PONTOS", &ext)
	if got := extrairCNPJ(cert); got != "98765432100" {
		t.Fatalf("CPF via OID = %q, esperado 98765432100", got)
	}
}

func TestAlinharCertificadoChave(t *testing.T) {
	key, leaf := gerarCertTeste(t, "TITULAR:11222333000181", nil)
	_, ca := gerarCertTeste(t, "AC INTERMEDIARIA", nil)
	gotLeaf, gotCAs := alinharCertificadoChave(key, ca, []*x509.Certificate{leaf})
	if gotLeaf != leaf || len(gotCAs) != 1 || gotCAs[0] != ca {
		t.Fatalf("alinharCertificadoChave não trocou leaf com CA: leaf=%v cas=%v", gotLeaf.Subject.CommonName, len(gotCAs))
	}
}

func TestCarregarPFXEncryptedContentConstruido(t *testing.T) {
	key, leaf := gerarCertTeste(t, "HELLISON DIEGO MOREIRA VIDAL:123.456.789-01", nil)
	senha := "Cont@bil15"
	derPFX, err := pkcs12.Modern2023.Encode(key, leaf, nil, senha)
	if err != nil {
		t.Fatal(err)
	}
	// Reescreve EncryptedContent [0] primitivo (0x80) para [0] construído BER (0xA0 0x80 0x04 ... 0x04 ... 0x00 0x00),
	// exatamente como Windows PFXExportCertStoreEx / BouncyCastle / ACs ICP-Brasil geram.
	var pdu p12PDU
	if _, err := asn1.Unmarshal(derPFX, &pdu); err != nil {
		t.Fatal(err)
	}
	var authSafe []byte
	if _, err := asn1.Unmarshal(pdu.AuthSafe.Content.Bytes, &authSafe); err != nil {
		t.Fatal(err)
	}
	var infos []p12ContentInfo
	if _, err := asn1.Unmarshal(authSafe, &infos); err != nil {
		t.Fatal(err)
	}
	alterou := false
	for i := range infos {
		if !infos[i].ContentType.Equal(oidPKCS7EncryptedData) {
			continue
		}
		var ed p12EncryptedData
		if _, err := asn1.Unmarshal(infos[i].Content.Bytes, &ed); err != nil {
			t.Fatal(err)
		}
		ct := ed.EncryptedContentInfo.EncryptedContent.Bytes
		mid := len(ct) / 2
		var chunks bytes.Buffer
		chunks.WriteByte(0x04)
		writeDERLength(&chunks, mid)
		chunks.Write(ct[:mid])
		chunks.WriteByte(0x04)
		writeDERLength(&chunks, len(ct)-mid)
		chunks.Write(ct[mid:])
		ed.EncryptedContentInfo.EncryptedContent = asn1.RawValue{
			Class:      asn1.ClassContextSpecific,
			Tag:        0,
			IsCompound: true,
			Bytes:      chunks.Bytes(),
		}
		raw, err := asn1.Marshal(ed)
		if err != nil {
			t.Fatal(err)
		}
		infos[i].Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: raw}
		alterou = true
	}
	if !alterou {
		t.Fatal("nenhum EncryptedData encontrado no PFX de teste")
	}
	newAuthSafeDER, err := asn1.Marshal(infos)
	if err != nil {
		t.Fatal(err)
	}
	newAuthSafeBER := derParaBERIndefinido(newAuthSafeDER, false)
	oct, err := asn1.Marshal(newAuthSafeBER)
	if err != nil {
		t.Fatal(err)
	}
	pdu.AuthSafe.Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: oct}
	dig, err := calcularMacPKCS12(&pdu.MacData, newAuthSafeBER, bmpSenhaPKCS12(senha))
	if err != nil {
		t.Fatal(err)
	}
	pdu.MacData.Mac.Digest = dig
	pfxDER, err := asn1.Marshal(pdu)
	if err != nil {
		t.Fatal(err)
	}
	pfxBER := derParaBERIndefinido(pfxDER, true)

	cert, err := CarregarPFX(pfxBER, senha)
	if err != nil {
		t.Fatalf("CarregarPFX falhou com EncryptedContent construído (0xA0 0x80): %v", err)
	}
	if cert.CNPJ != "12345678901" {
		t.Fatalf("CPF extraído de CN pontuado = %q, esperado 12345678901", cert.CNPJ)
	}
	if _, err := CarregarPFX(pfxBER, "senha-errada"); err == nil || !strings.Contains(err.Error(), "senha do certificado incorreta") {
		t.Fatalf("esperava erro de senha incorreta, obteve: %v", err)
	}
}

func TestParseRSABlobs(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key.Precompute()
	padBE := func(v *big.Int, n int) []byte {
		out := make([]byte, n)
		v.FillBytes(out)
		return out
	}
	padLE := func(v *big.Int, n int) []byte {
		b := padBE(v, n)
		for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
			b[i], b[j] = b[j], b[i]
		}
		return b
	}

	// 1. CNG BCRYPT_RSAPRIVATE_BLOB ("RSA2")
	eBytes := big.NewInt(int64(key.E)).Bytes()
	nLen := key.Size()
	pLen := nLen / 2
	var cng bytes.Buffer
	hdr := make([]byte, 24)
	binary.LittleEndian.PutUint32(hdr[0:4], bcryptRSAPrivateMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(nLen*8))
	binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(eBytes)))
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(nLen))
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(pLen))
	binary.LittleEndian.PutUint32(hdr[20:24], uint32(pLen))
	cng.Write(hdr)
	cng.Write(eBytes)
	cng.Write(padBE(key.N, nLen))
	cng.Write(padBE(key.Primes[0], pLen))
	cng.Write(padBE(key.Primes[1], pLen))
	gotCNG, err := parseBcryptRSABlob(cng.Bytes())
	if err != nil || !gotCNG.PublicKey.Equal(&key.PublicKey) {
		t.Fatalf("parseBcryptRSABlob RSA2 falhou: %v", err)
	}
	digest := make([]byte, 32)
	sig, err := rsa.SignPKCS1v15(rand.Reader, gotCNG, 0, digest)
	if err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, 0, digest, sig) != nil {
		t.Fatalf("assinatura com chave CNG falhou: %v", err)
	}

	// 2. CryptoAPI PRIVATEKEYBLOB (0x07 / "RSA2", little-endian)
	var capi bytes.Buffer
	chdr := make([]byte, 20)
	chdr[0] = 0x07
	chdr[1] = 0x02
	binary.LittleEndian.PutUint32(chdr[4:8], 0x0000A400)
	binary.LittleEndian.PutUint32(chdr[8:12], bcryptRSAPrivateMagic)
	binary.LittleEndian.PutUint32(chdr[12:16], uint32(nLen*8))
	binary.LittleEndian.PutUint32(chdr[16:20], uint32(key.E))
	capi.Write(chdr)
	capi.Write(padLE(key.N, nLen))
	capi.Write(padLE(key.Primes[0], pLen))
	capi.Write(padLE(key.Primes[1], pLen))
	capi.Write(padLE(key.Precomputed.Dp, pLen))
	capi.Write(padLE(key.Precomputed.Dq, pLen))
	capi.Write(padLE(key.Precomputed.Qinv, pLen))
	capi.Write(padLE(key.D, nLen))
	gotCAPI, err := parseCapiRSABlob(capi.Bytes())
	if err != nil || !gotCAPI.PublicKey.Equal(&key.PublicKey) || gotCAPI.D.Cmp(key.D) != 0 {
		t.Fatalf("parseCapiRSABlob falhou: %v", err)
	}
	sig2, err := rsa.SignPKCS1v15(rand.Reader, gotCAPI, 0, digest)
	if err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, 0, digest, sig2) != nil {
		t.Fatalf("assinatura com chave CAPI falhou: %v", err)
	}
}
