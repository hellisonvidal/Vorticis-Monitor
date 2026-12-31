package servicos

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"software.sslmate.com/src/go-pkcs12"

	"vorticis.com.br/monitor/internal/config"
	"vorticis.com.br/monitor/internal/keystore"
	"vorticis.com.br/monitor/internal/store"
)

func TestClienteNFSeRepresentanteLegal(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	cofre, err := keystore.Abrir(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := Novo(s, &config.Config{DataDir: dir}, cofre)

	emp := &store.Empresa{CNPJ: "38147857000101", RazaoSocial: "H D M VIDAL", UF: "PR", Ambiente: 1}
	if err := s.SalvarEmpresa(emp); err != nil {
		t.Fatal(err)
	}

	// Configurado sem certificado escolhido deve informar o motivo claramente.
	if err := s.SalvarNFSeEmpresa(emp.ID, "REPRESENTANTE_LEGAL", 0); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.ClienteNFSe(emp.ID); err == nil {
		t.Fatal("esperava erro quando representante legal não foi escolhido")
	}

	// Gera um e-CPF A1 de teste e cadastra como representante legal.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "HELLISON VIDAL:12345678901"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pfx, err := pkcs12.Modern2023.Encode(key, leaf, nil, "senha123")
	if err != nil {
		t.Fatal(err)
	}
	pc, err := cofre.Cifrar(pfx)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := cofre.Cifrar([]byte("senha123"))
	if err != nil {
		t.Fatal(err)
	}
	p := &store.Procurador{Nome: "Hellison Vidal", Documento: "12345678901", Tipo: "A1", PFX: pc, Senha: sc}
	if err := s.SalvarProcurador(p); err != nil {
		t.Fatal(err)
	}
	if err := s.SalvarNFSeEmpresa(emp.ID, "REPRESENTANTE_LEGAL", p.ID); err != nil {
		t.Fatal(err)
	}

	cli, gotEmp, via, err := m.ClienteNFSe(emp.ID)
	if err != nil {
		t.Fatalf("ClienteNFSe representante legal: %v", err)
	}
	if cli == nil || gotEmp.ID != emp.ID || via != "representante legal Hellison Vidal" {
		t.Fatalf("retorno inesperado: cli=%v emp=%+v via=%q", cli != nil, gotEmp, via)
	}
}
