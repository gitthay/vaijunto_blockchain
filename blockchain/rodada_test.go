package blockchain

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type redeRodadasTeste struct {
	nos            [4]*NoConsenso
	cfg            [4]ConfigConsenso
	srv            [4]*httptest.Server
	offline        [4]atomic.Bool
	bloqueiaCommit [4]atomic.Bool
}

func novaRedeRodadasTeste(t *testing.T) *redeRodadasTeste {
	t.Helper()
	r := &redeRodadasTeste{}
	aut := map[string]string{}
	var emissores []string
	for i := range r.cfg {
		c := GerarCarteiraDeterministica("rodadas-" + string(rune('A'+i)))
		aut[c.Endereco] = c.ChavePublica
		emissores = append(emissores, c.Endereco)
		r.cfg[i] = ConfigConsenso{ValidadorID: string(rune('A' + i)), Carteira: c, TotalValidadores: 4, ValidadoresAutorizados: aut, AlturaAtivacaoRodadas: 1}
	}
	for i := range r.cfg {
		var e error
		r.cfg[i].Cadeia, e = NovaBlockchainComEstado(filepath.Join(t.TempDir(), "blockchain.json"), emissores...)
		if e != nil {
			t.Fatal(e)
		}
		r.nos[i], e = NovoNoConsenso(r.cfg[i])
		if e != nil {
			t.Fatal(e)
		}
		j := i
		r.srv[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if r.offline[j].Load() || (r.bloqueiaCommit[j].Load() && req.URL.Path == rotaRodadas+"confirmacao") {
				http.Error(w, "offline", 503)
				return
			}
			m := http.NewServeMux()
			r.nos[j].RegistrarRotasHTTP(m)
			m.ServeHTTP(w, req)
		}))
		t.Cleanup(r.srv[i].Close)
	}
	for i := range r.cfg {
		for j := range r.cfg {
			if i != j {
				r.cfg[i].Peers = append(r.cfg[i].Peers, r.srv[j].URL)
			}
		}
		r.nos[i].AtualizarPeers(r.cfg[i].Peers, 4)
	}
	return r
}
func (r *redeRodadasTeste) reiniciar(t *testing.T, i int) {
	t.Helper()
	var e error
	r.cfg[i].Cadeia, e = NovaBlockchainComEstado(r.cfg[i].Cadeia.caminhoArquivo, r.cfg[i].Cadeia.emissores...)
	if e != nil {
		t.Fatal(e)
	}
	r.nos[i], e = NovoNoConsenso(r.cfg[i])
	if e != nil {
		t.Fatal(e)
	}
}
func TestRodadasRecuperaQuedaDuranteConfirmacao(t *testing.T) {
	r := novaRedeRodadasTeste(t)
	alice := GerarCarteiraDeterministica("alice-rodadas")
	tx, _ := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 100, 1, time.Now().Unix())
	r.bloqueiaCommit[2].Store(true)
	r.bloqueiaCommit[3].Store(true)
	if _, e := r.nos[0].executarRodada(r.cfg[0].Cadeia.UltimoBloco(), []Transacao{tx}, 1); !errors.Is(e, ErrQuorumNaoAtingido) {
		t.Fatalf("esperava interrupção: %v", e)
	}
	hash := r.nos[1].estadosRodadas[1].Preparado.Bloco.Hash
	r.reiniciar(t, 1)
	r.offline[0].Store(true)
	r.bloqueiaCommit[2].Store(false)
	r.bloqueiaCommit[3].Store(false)
	if e := r.nos[2].RecuperarPendencias(); e != nil {
		t.Fatal(e)
	}
	b := r.cfg[2].Cadeia.UltimoBloco()
	if b.Hash != hash || b.RodadaConsenso <= 1 || len(b.Votos) != 3 {
		t.Fatalf("não preservou certificado: rodada %d", b.RodadaConsenso)
	}
	if r.cfg[2].Cadeia.Estado().Saldo(alice.Endereco) != 100 {
		t.Fatal("saldo divergente")
	}
	r.offline[0].Store(false)
	if ok, e := r.nos[0].SincronizarComPeers(); !ok || e != nil {
		t.Fatalf("sync %v", e)
	}
	r.reiniciar(t, 0)
	if _, e := r.nos[0].ProporEConfirmarBloco([]Transacao{tx}); e != nil || r.cfg[0].Cadeia.Altura() != 2 {
		t.Fatalf("reenvio não idempotente: %v", e)
	}
	// Alterar o número da rodada invalida todas as assinaturas de confirmação.
	b.RodadaConsenso++
	if e := r.nos[0].ValidarQuorumBloco(b); e == nil {
		t.Fatal("aceitou certificado de outra rodada")
	}
}
func TestRodadasConflitoSemCertificado(t *testing.T) {
	r := novaRedeRodadasTeste(t)
	topo := r.cfg[0].Cadeia.UltimoBloco()
	alice := GerarCarteiraDeterministica("alice-conflito")
	tx1, _ := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 100, 1, time.Now().Unix())
	tx2, _ := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 200, 1, time.Now().Unix())
	p, _ := r.nos[0].novaRodada(topo, 1)
	var ms []mudancaRodada
	for _, n := range r.nos {
		m, e := n.prometerRodada(p)
		if e != nil {
			t.Fatal(e)
		}
		ms = append(ms, m)
	}
	var propostas [2]propostaRodada
	for i, tx := range []Transacao{tx1, tx2} {
		b, e := NovoBloco(topo, []Transacao{tx}, "A", r.cfg[0].Carteira, time.Now().Unix())
		if e != nil {
			t.Fatal(e)
		}
		b.Votos = nil
		q := propostaRodada{Pedido: p, Mudancas: ms, Bloco: b}
		q.Assinatura, _ = AssinarDados(r.cfg[0].Carteira.ChavePrivada, q.bytes())
		propostas[i] = q
	}
	// Simula coordenador equivocando: dois votos de preparo para cada candidato.
	for i, n := range r.nos {
		if _, e := n.prepararRodada(propostas[i/2]); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := r.nos[0].prepararRodada(propostas[1]); e == nil {
		t.Fatal("voto duplo na mesma rodada")
	}
	r.reiniciar(t, 0)
	if _, e := r.nos[0].prepararRodada(propostas[1]); e == nil {
		t.Fatal("reinício liberou voto")
	}
	// Outro coordenador obtém promessas assinadas e resolve o conflito na rodada 2.
	r.offline[0].Store(true)
	b, e := r.nos[1].ProporEConfirmarBloco([]Transacao{tx2})
	if e != nil {
		t.Fatal(e)
	}
	if b.RodadaConsenso <= 1 || r.cfg[1].Cadeia.Estado().Saldo(alice.Endereco) != 200 {
		t.Fatal("conflito não resolvido")
	}
	if _, e := r.nos[0].AvaliarProposta(propostas[0].Bloco); e == nil {
		t.Fatal("endpoint legado permitiu voto V2")
	}
}
func TestRodadasPropostaExpirada(t *testing.T) {
	for _, preparado := range []bool{false, true} {
		t.Run(map[bool]string{false: "sem_certificado", true: "com_certificado"}[preparado], func(t *testing.T) {
			r := novaRedeRodadasTeste(t)
			topo := r.cfg[0].Cadeia.UltimoBloco()
			alice := GerarCarteiraDeterministica("alice-expirada")
			ts := time.Now().Unix() - 120
			tx, _ := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 100, 1, ts)
			b, e := NovoBloco(topo, []Transacao{tx}, "A", r.cfg[0].Carteira, ts)
			if e != nil {
				t.Fatal(e)
			}
			b.Votos = nil
			p, _ := r.nos[0].novaRodada(topo, 1)
			var ms []mudancaRodada
			for _, n := range r.nos {
				m, e := n.prometerRodada(p)
				if e != nil {
					t.Fatal(e)
				}
				ms = append(ms, m)
			}
			prop := propostaRodada{Pedido: p, Mudancas: ms, Bloco: b}
			prop.Assinatura, _ = AssinarDados(r.cfg[0].Carteira.ChavePrivada, prop.bytes())
			if _, e := r.nos[0].prepararRodada(prop); e == nil {
				t.Fatal("aceitou proposta nova com timestamp expirado")
			}
			// Simula registros de votos emitidos antes da janela expirar, sem esperar 120s.
			c := certificadoPreparo{Rodada: 1, Bloco: b}
			for i := 0; i < 3; i++ {
				v := votoPreparo{Endereco: r.cfg[i].Carteira.Endereco, Publica: r.cfg[i].Carteira.ChavePublica}
				v.Assinatura, _ = AssinarDados(r.cfg[i].Carteira.ChavePrivada, bytesFase("PREPARO", b, 1))
				c.Votos = append(c.Votos, v)
			}
			for i := 0; i < 3; i++ {
				n := r.nos[i]
				st := n.estadosRodadas[1]
				st.Candidato = &b
				st.RodadaVoto = 1
				v := c.Votos[i]
				st.Voto = &v
				if preparado && i < 2 {
					st.Preparado = &c
				}
				if e = n.salvarRodada(1, st); e != nil {
					t.Fatal(e)
				}
			}
			r.reiniciar(t, 1)
			r.offline[0].Store(true)
			if e = r.nos[1].RecuperarPendencias(); e != nil {
				t.Fatal(e)
			}
			final := r.cfg[1].Cadeia.UltimoBloco()
			if final.RodadaConsenso <= 1 || r.cfg[1].Cadeia.Estado().Saldo(alice.Endereco) != 100 {
				t.Fatal("não recuperou")
			}
			if preparado && (final.Hash != b.Hash || final.Timestamp != ts) {
				t.Fatal("certificado preparado foi descartado")
			}
			if !preparado && (final.Hash == b.Hash || final.Timestamp <= ts) {
				t.Fatal("não recriou candidato sem certificado")
			}
		})
	}
}

func TestRodadasPreservaPreparadoERejeitaCommitAtrasado(t *testing.T) {
	r := novaRedeRodadasTeste(t)
	topo := r.cfg[0].Cadeia.UltimoBloco()
	alice := GerarCarteiraDeterministica("alice-lock")
	tx, _ := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 100, 1, time.Now().Unix())
	outra, _ := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 200, 1, time.Now().Unix())
	r.bloqueiaCommit[2].Store(true)
	r.bloqueiaCommit[3].Store(true)
	if _, e := r.nos[0].executarRodada(topo, []Transacao{tx}, 1); !errors.Is(e, ErrQuorumNaoAtingido) {
		t.Fatal(e)
	}
	c := r.nos[0].estadosRodadas[1].Preparado
	p, _ := r.nos[2].novaRodada(topo, 2)
	var ms []mudancaRodada
	for _, n := range r.nos {
		m, e := n.prometerRodada(p)
		if e != nil {
			t.Fatal(e)
		}
		ms = append(ms, m)
	}
	if _, e := r.nos[1].confirmarRodada(*c); e == nil {
		t.Fatal("assinou confirmação de rodada abandonada")
	}
	b, e := NovoBloco(topo, []Transacao{outra}, "C", r.cfg[2].Carteira, time.Now().Unix())
	if e != nil {
		t.Fatal(e)
	}
	b.Votos = nil
	q := propostaRodada{Pedido: p, Mudancas: ms, Bloco: b}
	q.Assinatura, _ = AssinarDados(r.cfg[2].Carteira.ChavePrivada, q.bytes())
	for _, n := range r.nos {
		if _, e = n.prepararRodada(q); e == nil {
			t.Fatal("aceitou substituição de candidato preparado")
		}
	}
	r.bloqueiaCommit[2].Store(false)
	r.bloqueiaCommit[3].Store(false)
	b, e = r.nos[3].ProporEConfirmarBloco([]Transacao{tx})
	if e != nil {
		t.Fatal(e)
	}
	if b.Hash != c.Bloco.Hash {
		t.Fatal("hash preparado alterado")
	}
}
