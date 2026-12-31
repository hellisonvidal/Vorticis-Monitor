package sefaz

import (
	"crypto/rsa"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
)

const (
	bcryptRSAPrivateMagic     = 0x32415352 // "RSA2"
	bcryptRSAFullPrivateMagic = 0x33415352 // "RSA3"
)

// parseBcryptRSABlob converte um BCRYPT_RSAFULLPRIVATE_BLOB ("RSA3") ou
// BCRYPT_RSAPRIVATE_BLOB ("RSA2") do Windows CNG em *rsa.PrivateKey.
func parseBcryptRSABlob(b []byte) (*rsa.PrivateKey, error) {
	if len(b) < 24 {
		return nil, errors.New("blob CNG RSA curto")
	}
	magic := binary.LittleEndian.Uint32(b[0:4])
	if magic != bcryptRSAPrivateMagic && magic != bcryptRSAFullPrivateMagic {
		return nil, fmt.Errorf("magic CNG RSA inválido: 0x%08x", magic)
	}
	cbExp := int(binary.LittleEndian.Uint32(b[8:12]))
	cbMod := int(binary.LittleEndian.Uint32(b[12:16]))
	cbP1 := int(binary.LittleEndian.Uint32(b[16:20]))
	cbP2 := int(binary.LittleEndian.Uint32(b[20:24]))
	off := 24
	if cbExp <= 0 || cbExp > 8 || cbMod <= 0 || cbP1 <= 0 || cbP2 <= 0 || off+cbExp+cbMod+cbP1+cbP2 > len(b) {
		return nil, errors.New("blob CNG RSA com tamanhos inválidos")
	}
	eBig := new(big.Int).SetBytes(b[off : off+cbExp])
	off += cbExp
	n := new(big.Int).SetBytes(b[off : off+cbMod])
	off += cbMod
	p := new(big.Int).SetBytes(b[off : off+cbP1])
	off += cbP1
	q := new(big.Int).SetBytes(b[off : off+cbP2])
	off += cbP2

	var d *big.Int
	if magic == bcryptRSAFullPrivateMagic && off+cbP1+cbP2+cbP1+cbMod <= len(b) {
		off += cbP1 + cbP2 + cbP1
		d = new(big.Int).SetBytes(b[off : off+cbMod])
	} else {
		one := big.NewInt(1)
		phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
		d = new(big.Int).ModInverse(eBig, phi)
		if d == nil {
			return nil, errors.New("não foi possível derivar expoente privado RSA")
		}
	}
	key := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: int(eBig.Int64())},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	key.Precompute()
	if err := key.Validate(); err != nil {
		return nil, err
	}
	return key, nil
}

// parseCapiRSABlob converte um PRIVATEKEYBLOB (0x07 / "RSA2") da CryptoAPI
// legada do Windows em *rsa.PrivateKey.
func parseCapiRSABlob(b []byte) (*rsa.PrivateKey, error) {
	if len(b) < 20 {
		return nil, errors.New("blob CAPI RSA curto")
	}
	if b[0] != 0x07 {
		return nil, fmt.Errorf("tipo de blob CAPI inválido: 0x%02x", b[0])
	}
	if binary.LittleEndian.Uint32(b[8:12]) != bcryptRSAPrivateMagic {
		return nil, errors.New("magic CAPI RSA inválido")
	}
	bitlen := int(binary.LittleEndian.Uint32(b[12:16]))
	pubexp := int(binary.LittleEndian.Uint32(b[16:20]))
	nLen := bitlen / 8
	pLen := bitlen / 16
	if bitlen <= 0 || bitlen%16 != 0 || 20+2*nLen+5*pLen > len(b) {
		return nil, errors.New("blob CAPI RSA truncado")
	}
	leBig := func(slice []byte) *big.Int {
		rev := make([]byte, len(slice))
		for i := range slice {
			rev[len(slice)-1-i] = slice[i]
		}
		return new(big.Int).SetBytes(rev)
	}
	off := 20
	n := leBig(b[off : off+nLen])
	off += nLen
	p := leBig(b[off : off+pLen])
	off += pLen
	q := leBig(b[off : off+pLen])
	off += pLen
	off += pLen + pLen + pLen // dp, dq, iqmp (recalculados em Precompute)
	d := leBig(b[off : off+nLen])

	key := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: pubexp},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	key.Precompute()
	if err := key.Validate(); err != nil {
		return nil, err
	}
	return key, nil
}
