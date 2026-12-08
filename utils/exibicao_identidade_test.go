package utils

import (
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"vaiJunto/blockchain"
)

// A exibição é responsabilidade das telas, não da camada de transporte.
func TestExibicaoChavePublicaOperacoes(t *testing.T) {
	carteira, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	saida, err := os.CreateTemp(t.TempDir(), "saida")
	if err != nil {
		t.Fatal(err)
	}
	defer saida.Close()
	original := os.Stdout
	os.Stdout = saida
	defer func() { os.Stdout = original }()
	// Simula a exibição na tela de cadastro e na tela de login.
	ExibirIdentidadePublica(carteira)
	ExibirIdentidadePublica(carteira)
	c, remoto := net.Pipe()
	defer c.Close()
	defer remoto.Close()
	verificadas := make(chan bool, 3)
	go func() {
		dec, enc := json.NewDecoder(remoto), json.NewEncoder(remoto)
		for i := 0; i < 3; i++ {
			var req MensagemRequisicao
			if dec.Decode(&req) != nil {
				return
			}
			verificadas <- ValidarOperacao(carteira.ChavePublica, req)
			if enc.Encode(MensagemResposta{Sucesso: true}) != nil {
				return
			}
		}
	}()
	for _, acao := range []TipoAcao{AcaoCadastrar, AcaoAutenticar} {
		if _, err := AutenticarConexao(c, acao, "teste@example.org", "senha-secreta-teste", TipoPassageiro, carteira); err != nil {
			t.Fatal(err)
		}
		if !<-verificadas {
			t.Fatal("autenticação sem assinatura válida")
		}
	}
	if _, err := EnviarOperacaoAssinada(c, MensagemRequisicao{Acao: AcaoSaldoTokens, Usuario: "teste@example.org"}, carteira); err != nil {
		t.Fatal(err)
	}
	if !<-verificadas {
		t.Fatal("consulta sem assinatura válida")
	}
	// Repetir o menu da carteira não deve repetir a chave.
	opcoes := []string{"invalida", "0"}
	MenuTokens("teste@example.org", carteira, func(MensagemRequisicao) (MensagemResposta, bool) {
		t.Fatal("requisição inesperada")
		return MensagemResposta{}, false
	}, func(string) string { v := opcoes[0]; opcoes = opcoes[1:]; return v })
	MenuReputacao("teste@example.org", carteira, nil, func(string) string { return "0" })
	MenuAuditoria("teste@example.org", carteira, nil, func(string) string { return "0" })
	os.Stdout = original
	dados, err := os.ReadFile(saida.Name())
	if err != nil {
		t.Fatal(err)
	}
	texto := string(dados)
	if strings.Count(texto, carteira.ChavePublica) != 3 || strings.Count(texto, carteira.Endereco) != 3 {
		t.Fatalf("identidade repetida ou ausente: %s", texto)
	}
	for _, segredo := range []string{carteira.ChavePrivada, "senha-secreta-teste"} {
		if strings.Contains(texto, segredo) {
			t.Fatal("informação privada na saída")
		}
	}
}
