package sefaz

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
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
