package blockchain

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestRecuperacaoCertificadoExpiradoEInicializacao(t *testing.T) {
	var c [4]*Carteira
	autorizados := map[string]string{}
	for i := range c {
		c[i] = GerarCarteiraDeterministica(string(rune('K' + i)))
		autorizados[c[i].Endereco] = c[i].ChavePublica
	}
	bc, e := NovaBlockchainComEstado(filepath.Join(t.TempDir(), "blockchain.json"), c[0].Endereco)
	if e != nil {
		t.Fatal(e)
	}
	cfg := ConfigConsenso{ValidadorID: "A", Carteira: c[0], Cadeia: bc, TotalValidadores: 4, ValidadoresAutorizados: autorizados}
	n, e := NovoNoConsenso(cfg)
	if e != nil {
		t.Fatal(e)
	}
	ts := time.Now().Unix() - 120
	tx, e := NovaTransacaoEmissao(c[0], c[1].Endereco, 10, 1, ts)
	if e != nil {
		t.Fatal(e)
	}
	b, e := NovoBloco(bc.UltimoBloco(), []Transacao{tx}, "A", c[0], ts)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = n.AvaliarProposta(b); e == nil {
		t.Fatal("voto novo em proposta expirada")
	}
	grupos := map[string]Bloco{}
	for i := 0; i < 3; i++ {
		v, e := b.AssinarVoto(string(rune('A'+i)), c[i])
		if e != nil {
			t.Fatal(e)
		}
		copia := b
		copia.Votos = []VotoValidador{v}
		n.agregarCandidato(grupos, copia, bc.UltimoBloco())
	}
	certificado := grupos[b.Hash]
	if e = n.ValidarQuorumBloco(certificado); e != nil {
		t.Fatal(e)
	}
	// Uma cadeia estruturalmente válida, mas sem assinaturas de quórum, não pode iniciar.
	if e = bc.AdicionarBloco(b); e != nil {
		t.Fatal(e)
	}
	if _, e = NovoNoConsenso(cfg); !errors.Is(e, ErrCadeiaAdulterada) {
		t.Fatalf("inicialização deveria rejeitar: %v", e)
	}
	// Outro nó com histórico válido aceita o certificado antigo sem emitir novos votos.
	bc2, e := NovaBlockchainComEstado(filepath.Join(t.TempDir(), "blockchain.json"), c[0].Endereco)
	if e != nil {
		t.Fatal(e)
	}
	cfg.Cadeia = bc2
	n, e = NovoNoConsenso(cfg)
	if e != nil {
		t.Fatal(e)
	}
	if e = n.ReceberBlocoConfirmado(certificado); e != nil {
		t.Fatal(e)
	}
	if bc2.Estado().Saldo(c[1].Endereco) != 10 {
		t.Fatal("saldo incorreto")
	}
	if _, e = NovoNoConsenso(cfg); e != nil {
		t.Fatal(e)
	}
}
