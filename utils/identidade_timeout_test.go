package utils

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
	"vaiJunto/blockchain"
)

func TestAutenticacaoSemDesafio(t *testing.T) {
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()
	carteira, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		var req MensagemRequisicao
		if json.NewDecoder(s).Decode(&req) != nil {
			return
		}
		ok := req.Acao == AcaoCadastrar && ValidarOperacao(carteira.ChavePublica, req)
		_ = json.NewEncoder(s).Encode(MensagemResposta{Sucesso: ok})
	}()
	resp, err := autenticarComPrazo(c, AcaoCadastrar, "teste", "teste", TipoPassageiro, carteira, time.Second)
	if err != nil || !resp.Sucesso {
		t.Fatalf("cadastro direto falhou: %v %v", resp, err)
	}
}
func TestAutenticacaoLimiteConfirmacao(t *testing.T) {
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()
	carteira, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	go func() { var req MensagemRequisicao; _ = json.NewDecoder(s).Decode(&req) }()
	_, err = autenticarComPrazo(c, AcaoCadastrar, "teste", "teste", TipoPassageiro, carteira, 80*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "resultado desconhecido") {
		t.Fatalf("erro inesperado: %v", err)
	}
}
