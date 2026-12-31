package sefaz

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"unicode/utf16"
)

// ber2der converte uma estrutura ASN.1 codificada em BER (incluindo comprimentos
// indefinidos 0x80…0x00 0x00, OCTET/BIT STRING construídas e comprimentos não
// mínimos) para DER estrito, aceito por encoding/asn1 e go-pkcs12.
//
// Certificados ICP-Brasil (.pfx/.p12) emitidos ou exportados por Windows,
// OpenSSL e diversas ACs brasileiras frequentemente usam BER com comprimento
// indefinido.
func ber2der(in []byte) ([]byte, error) {
	if len(in) == 0 {
		return nil, errors.New("asn1: entrada vazia")
	}
	var out bytes.Buffer
	pos, err := convertBERElement(in, 0, &out, 0)
	if err != nil {
		return nil, err
	}
	// Ignora apenas padding de zeros à direita (comum em alguns geradores .pfx).
	for _, b := range in[pos:] {
		if b != 0 {
			return nil, errors.New("asn1: dados extras após estrutura BER")
		}
	}
	return out.Bytes(), nil
}

const maxBERDepth = 64

func convertBERElement(in []byte, pos int, out *bytes.Buffer, depth int) (int, error) {
	if depth > maxBERDepth {
		return 0, errors.New("asn1: profundidade BER excessiva")
	}
	if pos >= len(in) {
		return 0, errors.New("asn1: fim inesperado dos dados BER")
	}

	tagStart := pos
	first := in[pos]
	pos++
	class := first >> 6
	constructed := (first & 0x20) != 0
	tagNum := int(first & 0x1f)
	if tagNum == 0x1f {
		tagNum = 0
		for {
			if pos >= len(in) {
				return 0, errors.New("asn1: tag BER truncada")
			}
			b := in[pos]
			pos++
			tagNum = (tagNum << 7) | int(b&0x7f)
			if b&0x80 == 0 {
				break
			}
		}
	}
	tagBytes := in[tagStart:pos]

	if pos >= len(in) {
		return 0, errors.New("asn1: comprimento BER truncado")
	}
	lenByte := in[pos]
	pos++

	indefinite := lenByte == 0x80
	if indefinite && !constructed {
		return 0, errors.New("asn1: comprimento indefinido em elemento primitivo")
	}

	var end int
	if !indefinite {
		var length int
		if lenByte&0x80 == 0 {
			length = int(lenByte)
		} else {
			nBytes := int(lenByte & 0x7f)
			if nBytes == 0 || nBytes > 4 || pos+nBytes > len(in) {
				return 0, errors.New("asn1: comprimento BER inválido")
			}
			for i := 0; i < nBytes; i++ {
				length = (length << 8) | int(in[pos])
				pos++
			}
		}
		if length < 0 || pos+length > len(in) {
			return 0, errors.New("asn1: conteúdo BER truncado")
		}
		end = pos + length
	}

	if !constructed {
		out.Write(tagBytes)
		writeDERLength(out, end-pos)
		out.Write(in[pos:end])
		return end, nil
	}

	// Em DER, strings primitivas (ex.: OCTET STRING 0x24, BIT STRING 0x23) não
	// podem ser construídas: seus fragmentos devem ser unidos em um único valor.
	if class == 0 && isUniversalStringTag(tagNum) {
		var joined bytes.Buffer
		var err error
		if tagNum == 3 { // BIT STRING
			pos, err = collectBERBitString(in, pos, indefinite, end, &joined, depth+1)
		} else {
			pos, err = collectBEROctetChunks(in, pos, indefinite, end, tagNum, &joined, depth+1)
		}
		if err != nil {
			return 0, err
		}
		primTag := make([]byte, len(tagBytes))
		copy(primTag, tagBytes)
		primTag[0] &^= 0x20 // limpa o bit constructed
		out.Write(primTag)
		writeDERLength(out, joined.Len())
		out.Write(joined.Bytes())
		return pos, nil
	}

	var body bytes.Buffer
	if indefinite {
		for {
			if pos+2 > len(in) {
				return 0, errors.New("asn1: marcador de fim BER (00 00) ausente")
			}
			if in[pos] == 0x00 && in[pos+1] == 0x00 {
				pos += 2
				break
			}
			var err error
			pos, err = convertBERElement(in, pos, &body, depth+1)
			if err != nil {
				return 0, err
			}
		}
	} else {
		for pos < end {
			var err error
			pos, err = convertBERElement(in, pos, &body, depth+1)
			if err != nil {
				return 0, err
			}
		}
		if pos != end {
			return 0, errors.New("asn1: tamanho inconsistente em elemento BER construído")
		}
	}

	out.Write(tagBytes)
	writeDERLength(out, body.Len())
	out.Write(body.Bytes())
	return pos, nil
}

func isUniversalStringTag(tag int) bool {
	switch tag {
	case 3, 4, 12, 18, 19, 20, 21, 22, 25, 26, 27, 28, 30:
		return true
	}
	return false
}

func collectBEROctetChunks(in []byte, pos int, indefinite bool, end, expectedTag int, dst *bytes.Buffer, depth int) (int, error) {
	if depth > maxBERDepth {
		return 0, errors.New("asn1: profundidade BER excessiva")
	}
	for {
		if indefinite {
			if pos+2 > len(in) {
				return 0, errors.New("asn1: marcador de fim BER ausente em OCTET STRING")
			}
			if in[pos] == 0x00 && in[pos+1] == 0x00 {
				return pos + 2, nil
			}
		} else if pos >= end {
			return pos, nil
		}
		var elem bytes.Buffer
		var err error
		pos, err = convertBERElement(in, pos, &elem, depth+1)
		if err != nil {
			return 0, err
		}
		raw := elem.Bytes()
		if len(raw) < 2 || int(raw[0]&0x1f) != expectedTag || (raw[0]&0xc0) != 0 {
			return 0, errors.New("asn1: fragmento inválido em string construída BER")
		}
		hdr, err := derHeaderLen(raw)
		if err != nil {
			return 0, err
		}
		dst.Write(raw[hdr:])
	}
}

func collectBERBitString(in []byte, pos int, indefinite bool, end int, dst *bytes.Buffer, depth int) (int, error) {
	if depth > maxBERDepth {
		return 0, errors.New("asn1: profundidade BER excessiva")
	}
	var chunks [][]byte
	for {
		if indefinite {
			if pos+2 > len(in) {
				return 0, errors.New("asn1: marcador de fim BER ausente em BIT STRING")
			}
			if in[pos] == 0x00 && in[pos+1] == 0x00 {
				pos += 2
				break
			}
		} else if pos >= end {
			break
		}
		var elem bytes.Buffer
		var err error
		pos, err = convertBERElement(in, pos, &elem, depth+1)
		if err != nil {
			return 0, err
		}
		raw := elem.Bytes()
		if len(raw) < 2 || raw[0] != 0x03 {
			return 0, errors.New("asn1: fragmento inválido em BIT STRING construída BER")
		}
		hdr, err := derHeaderLen(raw)
		if err != nil || hdr >= len(raw) {
			return 0, errors.New("asn1: BIT STRING vazia")
		}
		chunks = append(chunks, raw[hdr:])
	}
	if len(chunks) == 0 {
		dst.WriteByte(0)
		return pos, nil
	}
	unused := chunks[len(chunks)-1][0]
	dst.WriteByte(unused)
	for _, ch := range chunks {
		dst.Write(ch[1:])
	}
	return pos, nil
}

func derHeaderLen(b []byte) (int, error) {
	if len(b) < 2 {
		return 0, errors.New("asn1: cabeçalho DER curto")
	}
	p := 1
	if b[0]&0x1f == 0x1f {
		for p < len(b) && b[p]&0x80 != 0 {
			p++
		}
		p++
	}
	if p >= len(b) {
		return 0, errors.New("asn1: comprimento DER ausente")
	}
	lb := b[p]
	p++
	if lb&0x80 != 0 {
		p += int(lb & 0x7f)
	}
	if p > len(b) {
		return 0, errors.New("asn1: cabeçalho DER inválido")
	}
	return p, nil
}

func writeDERLength(out *bytes.Buffer, n int) {
	if n < 0x80 {
		out.WriteByte(byte(n))
		return
	}
	var tmp [4]byte
	i := len(tmp)
	for v := n; v > 0; v >>= 8 {
		i--
		tmp[i] = byte(v)
	}
	out.WriteByte(0x80 | byte(len(tmp)-i))
	out.Write(tmp[i:])
}

// ---------------- Normalização de PKCS#12 com BER interno ----------------

var (
	oidPKCS7Data          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidPKCS7EncryptedData = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 6}
	oidMacSHA1            = asn1.ObjectIdentifier{1, 3, 14, 3, 2, 26}
	oidMacSHA256          = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidMacSHA384          = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 2}
	oidMacSHA512          = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 3}
)

type p12PDU struct {
	Version  int
	AuthSafe p12ContentInfo
	MacData  p12MacData `asn1:"optional"`
}

type p12ContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"tag:0,explicit,optional"`
}

type p12EncryptedData struct {
	Version              int
	EncryptedContentInfo p12EncryptedContentInfo
}

type p12EncryptedContentInfo struct {
	ContentType                asn1.ObjectIdentifier
	ContentEncryptionAlgorithm pkix.AlgorithmIdentifier
	EncryptedContent           asn1.RawValue `asn1:"tag:0,optional"`
}

type p12MacData struct {
	Mac        p12DigestInfo
	MacSalt    []byte
	Iterations int `asn1:"optional,default:1"`
}

type p12DigestInfo struct {
	Algorithm pkix.AlgorithmIdentifier
	Digest    []byte
}

// normalizarPFXInterno converte AuthenticatedSafe, SafeContents internos e
// EncryptedContent ([0] IMPLICIT OCTET STRING construído 0xA0 → primitivo 0x80)
// de BER para DER. Valida o MAC original com a senha antes de reemitir o MAC.
func normalizarPFXInterno(derPFX []byte, senha string) ([]byte, error) {
	var pdu p12PDU
	if _, err := asn1.Unmarshal(derPFX, &pdu); err != nil {
		return nil, err
	}
	if !pdu.AuthSafe.ContentType.Equal(oidPKCS7Data) {
		return nil, errors.New("pkcs12: authSafe não é pkcs7-data")
	}
	var authSafeBytes []byte
	if _, err := asn1.Unmarshal(pdu.AuthSafe.Content.Bytes, &authSafeBytes); err != nil {
		return nil, err
	}

	// Verifica o MAC original (quando presente) para preservar a validação da senha.
	var macPass []byte
	temMac := len(pdu.MacData.Mac.Algorithm.Algorithm) > 0
	if temMac {
		macPass = bmpSenhaPKCS12(senha)
		if err := verificarMacPKCS12(&pdu.MacData, authSafeBytes, macPass); err != nil {
			if senha == "" {
				macPass = nil
				err = verificarMacPKCS12(&pdu.MacData, authSafeBytes, macPass)
			}
			if err != nil {
				return nil, err
			}
		}
	}

	// Converte o AuthenticatedSafe interno para DER.
	authSafeDER, err := ber2der(authSafeBytes)
	if err != nil {
		return nil, err
	}

	// Normaliza cada ContentInfo dentro de AuthenticatedSafe:
	// - pkcs7-data: converte SafeContents BER interno para DER;
	// - pkcs7-encryptedData: converte EncryptedContent [0] construído (0xA0)
	//   com fragmentos OCTET STRING (0x04) para [0] primitivo (0x80).
	var infos []p12ContentInfo
	if _, err := asn1.Unmarshal(authSafeDER, &infos); err == nil {
		mudou := false
		for i := range infos {
			switch {
			case infos[i].ContentType.Equal(oidPKCS7Data):
				var inner []byte
				if _, err := asn1.Unmarshal(infos[i].Content.Bytes, &inner); err != nil {
					continue
				}
				if innerDER, err := ber2der(inner); err == nil && !bytes.Equal(innerDER, inner) {
					if oct, err := asn1.Marshal(innerDER); err == nil {
						infos[i].Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: oct}
						mudou = true
					}
				}
			case infos[i].ContentType.Equal(oidPKCS7EncryptedData):
				var ed p12EncryptedData
				if _, err := asn1.Unmarshal(infos[i].Content.Bytes, &ed); err != nil {
					continue
				}
				ec := ed.EncryptedContentInfo.EncryptedContent
				if ec.Class == asn1.ClassContextSpecific && ec.Tag == 0 && ec.IsCompound {
					var joined bytes.Buffer
					if _, err := collectBEROctetChunks(ec.Bytes, 0, false, len(ec.Bytes), 4, &joined, 0); err == nil {
						ed.EncryptedContentInfo.EncryptedContent = asn1.RawValue{
							Class:      asn1.ClassContextSpecific,
							Tag:        0,
							IsCompound: false,
							Bytes:      joined.Bytes(),
						}
						if raw, err := asn1.Marshal(ed); err == nil {
							infos[i].Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: raw}
							mudou = true
						}
					}
				}
			}
		}
		if mudou {
			if b, err := asn1.Marshal(infos); err == nil {
				authSafeDER = b
			}
		}
	}

	if bytes.Equal(authSafeDER, authSafeBytes) {
		return derPFX, nil
	}

	oct, err := asn1.Marshal(authSafeDER)
	if err != nil {
		return nil, err
	}
	pdu.AuthSafe.Content = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: oct}

	if temMac {
		digest, err := calcularMacPKCS12(&pdu.MacData, authSafeDER, macPass)
		if err != nil {
			return nil, err
		}
		pdu.MacData.Mac.Digest = digest
	}

	return asn1.Marshal(pdu)
}

func bmpSenhaPKCS12(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(u16)*2+2)
	for _, r := range u16 {
		out = append(out, byte(r>>8), byte(r))
	}
	return append(out, 0, 0)
}

func calcularMacPKCS12(m *p12MacData, msg, pass []byte) ([]byte, error) {
	iter := m.Iterations
	if iter <= 0 {
		iter = 1
	}
	var (
		hFn  func() hash.Hash
		u, v int
	)
	switch {
	case m.Mac.Algorithm.Algorithm.Equal(oidMacSHA1):
		hFn, u, v = sha1.New, 20, 64
	case m.Mac.Algorithm.Algorithm.Equal(oidMacSHA256):
		hFn, u, v = sha256.New, 32, 64
	case m.Mac.Algorithm.Algorithm.Equal(oidMacSHA384):
		hFn, u, v = sha512.New384, 48, 128
	case m.Mac.Algorithm.Algorithm.Equal(oidMacSHA512):
		hFn, u, v = sha512.New, 64, 128
	default:
		return nil, fmt.Errorf("algoritmo de MAC PKCS#12 não suportado: %s", m.Mac.Algorithm.Algorithm)
	}
	key := kdfPKCS12(hFn, u, v, m.MacSalt, pass, iter, 3, u)
	mac := hmac.New(hFn, key)
	mac.Write(msg)
	return mac.Sum(nil), nil
}

func verificarMacPKCS12(m *p12MacData, msg, pass []byte) error {
	exp, err := calcularMacPKCS12(m, msg, pass)
	if err != nil {
		return err
	}
	if !hmac.Equal(m.Mac.Digest, exp) {
		return errors.New("pkcs12: senha incorreta")
	}
	return nil
}

// kdfPKCS12 implementa RFC 7292 Apêndice B.2 (derivação de chave do MAC PKCS#12).
func kdfPKCS12(newHash func() hash.Hash, u, v int, salt, password []byte, r int, id byte, size int) []byte {
	d := bytes.Repeat([]byte{id}, v)
	pad := func(src []byte) []byte {
		if len(src) == 0 {
			return nil
		}
		n := v * ((len(src) + v - 1) / v)
		out := make([]byte, n)
		for i := 0; i < n; i++ {
			out[i] = src[i%len(src)]
		}
		return out
	}
	I := append(pad(salt), pad(password)...)
	c := (size + u - 1) / u
	var A []byte
	one := big.NewInt(1)
	mod := new(big.Int).Lsh(one, uint(v*8))
	for i := 0; i < c; i++ {
		h := newHash()
		h.Write(d)
		h.Write(I)
		ai := h.Sum(nil)
		for j := 1; j < r; j++ {
			h.Reset()
			h.Write(ai)
			ai = h.Sum(nil)
		}
		A = append(A, ai...)
		if i+1 < c && len(I) > 0 {
			B := pad(ai)
			bInt := new(big.Int).SetBytes(B)
			bInt.Add(bInt, one)
			for k := 0; k < len(I); k += v {
				ij := new(big.Int).SetBytes(I[k : k+v])
				ij.Add(ij, bInt)
				ij.Mod(ij, mod)
				ij.FillBytes(I[k : k+v])
			}
		}
	}
	return A[:size]
}
