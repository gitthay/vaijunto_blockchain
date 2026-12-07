package utils

import (
	"net"
	"os"
	"strings"
	"testing"
	"vaiJunto/blockchain"
)

// Mesmo quando a conexão falha, a identidade efetivamente usada é apresentada.
func TestExibicaoChavePublicaOperacoes(t *testing.T) {
	carteira, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	outra, err := blockchain.GerarCarteira()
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
	c, remoto := net.Pipe()
	c.Close()
	remoto.Close()
	_, _ = AutenticarConexao(c, AcaoCadastrar, "teste@example.org", "senha-secreta-teste", TipoPassageiro, carteira)
	_, _ = AutenticarConexao(c, AcaoAutenticar, "teste@example.org", "senha-secreta-teste", TipoPassageiro, carteira)
	_, _ = EnviarOperacaoAssinada(c, MensagemRequisicao{Acao: AcaoSaldoTokens}, carteira)
	_, _ = EnviarOperacaoAssinada(c, MensagemRequisicao{Acao: AcaoSaldoTokens}, outra)
	ExibirIdentidadePublica(carteira)
	os.Stdout = original
	dados, err := os.ReadFile(saida.Name())
	if err != nil {
		t.Fatal(err)
	}
	texto := string(dados)
	if strings.Count(texto, carteira.ChavePublica) != 4 || strings.Count(texto, outra.ChavePublica) != 1 {
		t.Fatalf("chaves incorretas na saída: %s", texto)
	}
	for _, segredo := range []string{carteira.ChavePrivada, outra.ChavePrivada, "senha-secreta-teste"} {
		if strings.Contains(texto, segredo) {
			t.Fatal("informação privada na saída")
		}
	}
}
