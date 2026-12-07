package blockchain

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestRestauracaoHistoricoAdulterado(t *testing.T) {
	for _, caso := range []string{"hash", "sem-quorum", "json-truncado", "vazio", "ausente"} {
		t.Run(caso, func(t *testing.T) {
			r := novaRedeRodadasTeste(t)
			alice := GerarCarteiraDeterministica("alice-restauracao")
			tx, err := NovaTransacaoEmissao(r.cfg[0].Carteira, alice.Endereco, 100, 1, time.Now().Unix())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = r.nos[0].ProporEConfirmarBloco([]Transacao{tx}); err != nil {
				t.Fatal(err)
			}
			alvo := 3
			cfg := r.cfg[alvo]
			path := cfg.Cadeia.CaminhoArquivo()
			r.offline[alvo].Store(true)
			// Continua confirmando operações enquanto D está fora do ar.
			tx2, err := NovaTransacaoTransferencia(alice, r.cfg[1].Carteira.Endereco, 30, 1, time.Now().Unix())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = r.nos[0].ProporEConfirmarBloco([]Transacao{tx2}); err != nil {
				t.Fatal(err)
			}
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			corrompido := original
			switch caso {
			case "hash", "sem-quorum":
				var bs []Bloco
				if err = json.Unmarshal(original, &bs); err != nil {
					t.Fatal(err)
				}
				if caso == "hash" {
					bs[1].Hash = "adulterado"
				} else {
					bs[1].Votos = nil
				}
				corrompido, err = json.Marshal(bs)
				if err != nil {
					t.Fatal(err)
				}
			case "json-truncado":
				corrompido = []byte("[{\"indice\":0")
			case "vazio":
				corrompido = []byte{}
			case "ausente":
				if err = os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			if caso != "ausente" {
				if err = os.WriteFile(path, corrompido, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err = os.WriteFile(cfg.Cadeia.ArquivoEstado(), []byte(`{"saldos":{"falso":999999}}`), 0600); err != nil {
				t.Fatal(err)
			}
			votosAntes, err := os.ReadFile(path + ".rodadas.json")
			if err != nil {
				t.Fatal(err)
			}
			// Falha fechada: dois peers não são suficientes nesta política de recuperação.
			r.offline[2].Store(true)
			bc, backup, err := AbrirBlockchainPermissionada(path, cfg.Cadeia.emissores, cfg)
			if !errors.Is(err, ErrRecuperacaoAguardandoPeers) || bc != nil {
				t.Fatalf("esperava aguardar: %v", err)
			}
			if caso != "ausente" {
				dados, e := os.ReadFile(backup)
				if e != nil || !bytes.Equal(dados, corrompido) {
					t.Fatal("quarentena incorreta", e)
				}
			}
			r.offline[2].Store(false)
			bc, b2, err := AbrirBlockchainPermissionada(path, cfg.Cadeia.emissores, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if b2 != backup {
				t.Fatal("backup duplicado")
			}
			if bc.Altura() != 3 || bc.UltimoBloco().Hash != r.cfg[0].Cadeia.UltimoBloco().Hash || bc.Estado().Saldo(alice.Endereco) != 70 || bc.Estado().ProximoNonce(alice.Endereco) != 2 {
				t.Fatal("estado não restaurado")
			}
			if bc.Estado().Snapshot().RaizEstado != r.cfg[0].Cadeia.Estado().Snapshot().RaizEstado {
				t.Fatal("raiz divergente")
			}
			votosDepois, err := os.ReadFile(path + ".rodadas.json")
			if err != nil || !bytes.Equal(votosAntes, votosDepois) {
				t.Fatal("registro de rodadas alterado", err)
			}
			cfg.Cadeia = bc
			r.cfg[alvo] = cfg
			r.nos[alvo], err = NovoNoConsenso(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r.offline[alvo].Store(false)
			r.offline[0].Store(true)
			tx3, err := NovaTransacaoTransferencia(alice, r.cfg[2].Carteira.Endereco, 10, 2, time.Now().Unix())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = r.nos[alvo].ProporEConfirmarBloco([]Transacao{tx3}); err != nil {
				t.Fatal(err)
			}
			if bc.Estado().Saldo(alice.Endereco) != 60 {
				t.Fatal("nó recuperado não retomou consenso")
			}
			// Boot saudável não deve criar outra quarentena.
			if _, b, e := AbrirBlockchainPermissionada(path, bc.emissores, cfg); e != nil || b != "" {
				t.Fatal("boot saudável", e)
			}
		})
	}
}

func TestRestauracaoRejeitaHistoricoRemotoSemQuorum(t *testing.T) {
	r := novaRedeRodadasTeste(t)
	tx, err := NovaTransacaoEmissao(r.cfg[0].Carteira, r.cfg[1].Carteira.Endereco, 20, 1, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.nos[0].ProporEConfirmarBloco([]Transacao{tx}); err != nil {
		t.Fatal(err)
	}
	cfg := r.cfg[3]
	path := cfg.Cadeia.CaminhoArquivo()
	if err = os.WriteFile(path, []byte("adulterado"), 0600); err != nil {
		t.Fatal(err)
	}
	forjada := r.cfg[0].Cadeia.ObterBlocos()
	forjada[1].Votos = nil
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		resp, e := r.nos[0].responderHistorico(req.URL.Query().Get("desafio"), forjada)
		if e != nil {
			http.Error(w, "erro", 500)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	cfg.Peers = append([]string(nil), cfg.Peers...)
	cfg.Peers[0] = srv.URL
	if bc, _, err := AbrirBlockchainPermissionada(path, cfg.Cadeia.emissores, cfg); bc != nil || !errors.Is(err, ErrRecuperacaoAguardandoPeers) {
		t.Fatalf("aceitou histórico remoto sem quórum: %v", err)
	}
}

func TestRestauracaoRejeitaGenesisDuplicado(t *testing.T) {
	b := CriarBlocoGenesis()
	if ValidarCadeia([]Bloco{b, b}) == nil {
		t.Fatal("gênesis duplicado aceito")
	}
}

func TestRestauracaoRejeitaReplayEIdentidadeDuplicada(t *testing.T) {
	r := novaRedeRodadasTeste(t)
	cfg := r.cfg[3]
	path := cfg.Cadeia.CaminhoArquivo()
	if err := os.WriteFile(path, []byte("adulterado"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, replay := range []bool{true, false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			desafio := req.URL.Query().Get("desafio")
			if replay {
				desafio = "desafio-antigo"
			}
			resp, e := r.nos[1].responderHistorico(desafio, r.cfg[1].Cadeia.ObterBlocos())
			if e != nil {
				http.Error(w, "erro", 500)
				return
			}
			_ = json.NewEncoder(w).Encode(resp)
		}))
		cfg.Peers = append([]string(nil), r.cfg[3].Peers...)
		cfg.Peers[0] = srv.URL
		bc, _, err := AbrirBlockchainPermissionada(path, cfg.Cadeia.emissores, cfg)
		srv.Close()
		if bc != nil || !errors.Is(err, ErrRecuperacaoAguardandoPeers) {
			t.Fatalf("aceitou replay ou identidade duplicada: %v", err)
		}
	}
}
