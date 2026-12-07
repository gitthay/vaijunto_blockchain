package utils

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"vaiJunto/blockchain"
)

func TestProvaIdentidade(t *testing.T) {
	c, _ := blockchain.GerarCarteira()
	outra, _ := blockchain.GerarCarteira()
	raw, _ := json.Marshal(ProvaIdentidade{Email: "a", Senha: "teste", Tipo: TipoPassageiro, ChavePublica: c.ChavePublica})
	req := MensagemRequisicao{Acao: AcaoAutenticar, Usuario: "a", Payload: raw}
	if err := AssinarOperacao(&req, c); err != nil {
		t.Fatal(err)
	}
	if !ValidarOperacao(c.ChavePublica, req) {
		t.Fatal("prova válida rejeitada")
	}
	if ValidarOperacao(outra.ChavePublica, req) {
		t.Fatal("chave alheia aceita")
	}
	alterada := req
	alterada.Acao = AcaoCadastrar
	if ValidarOperacao(c.ChavePublica, alterada) {
		t.Fatal("troca de ação")
	}
	alterada = req
	alterada.Usuario = "b"
	if ValidarOperacao(c.ChavePublica, alterada) {
		t.Fatal("troca de identidade")
	}
	alterada = req
	alterada.Payload = json.RawMessage(`{"email":"a","senha":"outra"}`)
	if ValidarOperacao(c.ChavePublica, alterada) {
		t.Fatal("alteração do conteúdo")
	}
	expirada := req
	expirada.TimestampIdentidade -= 120
	dados, _ := dadosOperacao(expirada)
	expirada.Assinatura, _ = blockchain.AssinarDados(c.ChavePrivada, dados)
	if ValidarOperacao(c.ChavePublica, expirada) {
		t.Fatal("requisição expirada aceita")
	}
	anterior := ArquivoUsuarios
	ArquivoUsuarios = filepath.Join(t.TempDir(), "usuarios.json")
	defer func() { ArquivoUsuarios = anterior }()
	if err := ConsumirOperacaoAssinada(c.ChavePublica, req); err != nil {
		t.Fatal(err)
	}
	if err := ConsumirOperacaoAssinada(c.ChavePublica, req); err == nil {
		t.Fatal("replay aceito")
	}
}
func TestAutorizacaoCarona(t *testing.T) {
	req := MensagemRequisicao{Acao: AcaoPublicarCarona, Usuario: "a", Payload: json.RawMessage(`{"motorista_id":"b"}`)}
	if AutorizarAcaoIdentidade(TipoMotorista, req) {
		t.Fatal("publicação em nome alheio")
	}
	req.Payload = json.RawMessage(`{"motorista_id":"a"}`)
	if !AutorizarAcaoIdentidade(TipoMotorista, req) || AutorizarAcaoIdentidade(TipoPassageiro, req) {
		t.Fatal("papel incorreto")
	}
}
