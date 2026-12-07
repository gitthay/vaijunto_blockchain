package main

import (
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"
	"vaiJunto/blockchain"
	"vaiJunto/utils"
)

func TestIdentidadeTCPSemDesafio(t *testing.T) {
	dir := t.TempDir()
	usuarios, logPath := utils.ArquivoUsuarios, utils.ArquivoLog
	utils.ArquivoUsuarios = filepath.Join(dir, "usuarios.json")
	utils.ArquivoLog = filepath.Join(dir, "servidor.log")
	defer func() { utils.ArquivoUsuarios = usuarios; utils.ArquivoLog = logPath }()
	iniciarWorkersFilaRequisicoes(1)
	cart, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	outra, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	conectar := func() (net.Conn, func()) {
		c, s := net.Pipe()
		done := make(chan struct{})
		go func() { gerenciarConexao(s); close(done) }()
		return c, func() { c.Close(); <-done }
	}
	c, fechar := conectar()
	resp, err := utils.AutenticarConexao(c, utils.AcaoCadastrar, "teste", "senha-teste", utils.TipoMotorista, cart)
	fechar()
	if err != nil || !resp.Sucesso {
		t.Fatalf("cadastro: %v %v", resp, err)
	}
	c, fechar = conectar()
	resp, err = utils.AutenticarConexao(c, utils.AcaoAutenticar, "teste", "senha-teste", utils.TipoMotorista, outra)
	fechar()
	if err != nil || resp.Sucesso {
		t.Fatalf("chave alheia: %v %v", resp, err)
	}
	c, fechar = conectar()
	defer fechar()
	resp, err = utils.AutenticarConexao(c, utils.AcaoAutenticar, "teste", "senha-teste", utils.TipoMotorista, cart)
	if err != nil || !resp.Sucesso {
		t.Fatalf("login: %v %v", resp, err)
	}
	req := utils.MensagemRequisicao{Acao: utils.AcaoPublicarCarona, Usuario: "teste", Payload: json.RawMessage(`{"motorista_id":"alheio"}`)}
	resp, err = utils.EnviarOperacaoAssinada(c, req, cart)
	if err != nil || resp.Sucesso {
		t.Fatalf("publicação alheia: %v %v", resp, err)
	}
	req = utils.MensagemRequisicao{Acao: utils.TipoAcao("TESTE_SEM_EFEITO"), Usuario: "teste"}
	if err = utils.AssinarOperacao(&req, cart); err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(time.Second))
	enc, dec := json.NewEncoder(c), json.NewDecoder(c)
	for i := 0; i < 2; i++ {
		if err = enc.Encode(req); err != nil {
			t.Fatal(err)
		}
		resp = utils.MensagemResposta{}
		if err = dec.Decode(&resp); err != nil {
			t.Fatal(err)
		}
	}
	if resp.Mensagem != "requisição já utilizada" {
		t.Fatalf("replay não rejeitado: %v", resp)
	}
}
