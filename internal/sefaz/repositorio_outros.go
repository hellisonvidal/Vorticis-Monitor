//go:build !windows

package sefaz

import (
	"crypto/rsa"
	"crypto/x509"
)

// ListarRepositorio lista os certificados instalados (somente Windows).
func ListarRepositorio() ([]CertRepositorio, error) { return nil, errSemRepositorio }

// CarregarRepositorio abre um certificado instalado pelo thumbprint (somente Windows).
func CarregarRepositorio(impressao string) (*Certificado, error) { return nil, errSemRepositorio }

// ExportarRepositorio exporta o certificado instalado para .pfx (somente Windows).
func ExportarRepositorio(impressao, senha string) ([]byte, error) { return nil, errSemRepositorio }

// importarPFXWindows está disponível apenas no Windows.
func importarPFXWindows(pfx []byte, senha string) (*rsa.PrivateKey, *x509.Certificate, []*x509.Certificate, error) {
	return nil, nil, nil, errSemRepositorio
}
