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

func TestRecuperacaoConsenso(t *testing.T) {
	var nos [4]*NoConsenso
	var cfg [4]ConfigConsenso
	var srv [4]*httptest.Server
	var offline [4]atomic.Bool
	var bloquearVoto [4]atomic.Bool
	autorizados := map[string]string{}
	var emissores []string
	for i := range cfg {
		c := GerarCarteiraDeterministica(string(rune('A' + i)))
		cfg[i] = ConfigConsenso{ValidadorID: string(rune('A' + i)), Carteira: c, TotalValidadores: 4, ValidadoresAutorizados: autorizados}
		autorizados[c.Endereco] = c.ChavePublica
		emissores = append(emissores, c.Endereco)
	}
	for i := range cfg {
		var e error
		cfg[i].Cadeia, e = NovaBlockchainComEstado(filepath.Join(t.TempDir(), "blockchain.json"), emissores...)
		if e != nil {
			t.Fatal(e)
		}
		nos[i], e = NovoNoConsenso(cfg[i])
		if e != nil {
			t.Fatal(e)
		}
		j := i
		srv[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if offline[j].Load() || (bloquearVoto[j].Load() && r.URL.Path == "/api/blockchain/propor") {
				http.Error(w, "offline", 503)
				return
			}
			mux := http.NewServeMux()
			nos[j].RegistrarRotasHTTP(mux)
			mux.ServeHTTP(w, r)
		}))
		t.Cleanup(srv[i].Close)
	}
	for i := range cfg {
		for j := range cfg {
			if i != j {
				cfg[i].Peers = append(cfg[i].Peers, srv[j].URL)
			}
		}
		nos[i].AtualizarPeers(cfg[i].Peers, 4)
	}
	alice := GerarCarteiraDeterministica("recuperacao-alice")
	tx, e := NovaTransacaoEmissao(cfg[0].Carteira, alice.Endereco, 100, 1, time.Now().Unix())
	if e != nil {
		t.Fatal(e)
	}
	offline[2].Store(true)
	offline[3].Store(true)
	if _, e = nos[0].ProporEConfirmarBloco([]Transacao{tx}); !errors.Is(e, ErrQuorumNaoAtingido) {
		t.Fatalf("esperava falta de quorum: %v", e)
	}
	if len(nos[0].votosEmitidos) != 0 {
		t.Fatal("votou sem disponibilidade")
	}
	offline[2].Store(false)
	bloquearVoto[2].Store(true)
	if _, e = nos[0].ProporEConfirmarBloco([]Transacao{tx}); !errors.Is(e, ErrQuorumNaoAtingido) {
		t.Fatalf("esperava falha durante votação: %v", e)
	}
	hash := nos[0].votosEmitidos[1]
	if hash == "" {
		t.Fatal("voto ausente")
	}
	// Reabre a blockchain e o consenso com o mesmo disco (sem apagar o voto anterior).
	cfg[0].Cadeia, e = NovaBlockchainComEstado(cfg[0].Cadeia.caminhoArquivo, emissores...)
	if e != nil {
		t.Fatal(e)
	}
	nos[0], e = NovoNoConsenso(cfg[0])
	if e != nil {
		t.Fatal(e)
	}
	outro, _ := NovaTransacaoEmissao(cfg[0].Carteira, alice.Endereco, 200, 1, time.Now().Unix())
	bloquearVoto[2].Store(false)
	if _, e = nos[0].ProporEConfirmarBloco([]Transacao{outro}); !errors.Is(e, ErrPropostaRejeitada) {
		t.Fatalf("voto conflitante deveria falhar: %v", e)
	}
	b, e := nos[0].ProporEConfirmarBloco([]Transacao{tx})
	if e != nil || b.Hash != hash || len(b.Votos) < 3 {
		t.Fatalf("falha ao recuperar proposta: %v", e)
	}
	if cfg[0].Cadeia.Estado().Saldo(alice.Endereco) != 100 {
		t.Fatal("saldo incorreto")
	}
	if _, e = nos[0].ProporEConfirmarBloco([]Transacao{tx}); e != nil || cfg[0].Cadeia.Altura() != 2 {
		t.Fatalf("reenvio não idempotente: %v", e)
	}
	offline[3].Store(false)
	if ok, e := nos[3].SincronizarComPeers(); !ok || e != nil {
		t.Fatalf("sincronização: %v", e)
	}
	if cfg[3].Cadeia.Estado().Saldo(alice.Endereco) != 100 {
		t.Fatal("saldo divergente")
	}
	// Falha do proponente original: um validador que ainda não votou retoma o candidato.
	tx2, _ := NovaTransacaoEmissao(cfg[0].Carteira, alice.Endereco, 50, 2, time.Now().Unix())
	bloquearVoto[2].Store(true)
	bloquearVoto[3].Store(true)
	if _, e = nos[0].ProporEConfirmarBloco([]Transacao{tx2}); !errors.Is(e, ErrQuorumNaoAtingido) {
		t.Fatalf("esperava interrupção da votação: %v", e)
	}
	hash2 := nos[0].votosEmitidos[2]
	offline[0].Store(true)
	bloquearVoto[2].Store(false)
	bloquearVoto[3].Store(false)
	b, e = nos[2].ProporEConfirmarBloco([]Transacao{tx2})
	if e != nil || b.Hash != hash2 || len(b.Votos) < 3 {
		t.Fatalf("novo proponente não retomou o hash original: %v", e)
	}
	if cfg[2].Cadeia.Estado().Saldo(alice.Endereco) != 150 {
		t.Fatal("saldo divergente após failover")
	}
	offline[0].Store(false)
	if ok, e := nos[0].SincronizarComPeers(); !ok || e != nil {
		t.Fatalf("recuperação do proponente original: %v", e)
	}
	if cfg[0].Cadeia.Estado().Saldo(alice.Endereco) != 150 {
		t.Fatal("saldo incorreto após retorno")
	}

	// Simula perda da mensagem de confirmação: três votos persistidos,
	// mas nenhuma confirmação. Recuperação sem reenviar as transações.
	tx3, _ := NovaTransacaoEmissao(cfg[0].Carteira, alice.Endereco, 25, 3, time.Now().Unix())
	topo := cfg[0].Cadeia.UltimoBloco()
	b3, e := NovoBloco(topo, []Transacao{tx3}, cfg[0].ValidadorID, cfg[0].Carteira, time.Now().Unix())
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 3; i++ {
		if _, e = nos[i].AvaliarProposta(b3); e != nil {
			t.Fatal(e)
		}
	}
	if e = nos[3].RecuperarPendencias(); e != nil {
		t.Fatal(e)
	}
	if cfg[3].Cadeia.Estado().Saldo(alice.Endereco) != 175 {
		t.Fatal("recuperação automática falhou")
	}

}
