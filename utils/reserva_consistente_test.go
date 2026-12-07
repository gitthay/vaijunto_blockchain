package utils

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"vaiJunto/blockchain"
)

func TestEscrowCommitPendenteRecuperavel(t *testing.T) {
	dir := t.TempDir()
	oldC, oldR, oldL := ArquivoCaronas, ArquivoReservas, ArquivoLog
	oldURL, oldID := ServidorAtualURL, EmpresaAtualID
	oldChain, oldKey := CadeiaLocal, CarteiraValidador
	t.Cleanup(func() {
		ArquivoCaronas, ArquivoReservas, ArquivoLog = oldC, oldR, oldL
		ServidorAtualURL, EmpresaAtualID = oldURL, oldID
		CadeiaLocal, CarteiraValidador = oldChain, oldKey
	})
	ArquivoCaronas, ArquivoReservas, ArquivoLog = filepath.Join(dir, "caronas.json"), filepath.Join(dir, "reservas.json"), filepath.Join(dir, "servidor.log")
	ServidorAtualURL, EmpresaAtualID = "http://local", "A"
	CarteiraValidador = blockchain.GerarCarteiraDeterministica("validador-teste")
	var err error
	CadeiaLocal, err = blockchain.NovaBlockchainComEstado(filepath.Join(dir, "blockchain.json"), CarteiraValidador.Endereco)
	if err != nil {
		t.Fatal(err)
	}
	p := blockchain.GerarCarteiraDeterministica("passageiro-teste")
	m := blockchain.GerarCarteiraDeterministica("motorista-teste")
	emitir, _ := blockchain.NovaTransacaoEmissao(CarteiraValidador, p.Endereco, 100, 1, time.Now().Unix())
	if _, err = submeterTransacaoLocked(emitir); err != nil {
		t.Fatal(err)
	}
	if err = gravarJSONDuravel(ArquivoCaronas, []Carona{{ID: "CAR-1", Ativa: true, AssentosTot: 1, Trechos: []Trecho{{Origem: "A", Destino: "B", AssentosLivre: 1}}}}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(ArquivoReservas, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	var falha atomic.Bool
	falha.Store(true)
	var aborts atomic.Int32
	remoto := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/2pc/commit":
			if falha.Load() {
				http.Error(w, "offline", 503)
				return
			}
		case "/api/2pc/abort":
			aborts.Add(1)
		}
		_ = json.NewEncoder(w).Encode(Resposta2PC{Sucesso: true})
	}))
	defer remoto.Close()
	id := "RES-0123456789abcdef0123456789abcdef"
	tx, err := blockchain.NovaTransacaoCriarEscrow(p, blockchain.PayloadCriarEscrow{ReservaID: id, ValorTotal: 40, Trechos: []blockchain.PagamentoTrecho{{TrechoID: "1", Motorista: m.Endereco, Valor: 40}}}, 1, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	it := Itinerario{PrecoTotal: 40, Trechos: []ArestaTrecho{{CaronaID: "CAR-1", Origem: "A", Destino: "B", ServidorURL: ServidorAtualURL}, {CaronaID: "CAR-2", Origem: "B", Destino: "C", ServidorURL: remoto.URL}}}
	if _, err = coordenarEscrow("pass", it, id, tx); err == nil {
		t.Fatal("esperava COMMIT pendente")
	}
	if aborts.Load() != 0 {
		t.Fatal("ABORT indevido após escrow")
	}
	if CadeiaLocal.Estado().Saldo(p.Endereco) != 60 {
		t.Fatal("saldo incorreto")
	}
	LiberarAssentosLocais(id, nil)
	cs, _ := CarregarCaronas()
	if cs[0].Trechos[0].AssentosLivre != 0 {
		t.Fatal("assento liberado indevidamente")
	}
	// Reinicia o ledger e o estado volátil; o journal contém o plano completo.
	CadeiaLocal, err = blockchain.NovaBlockchainComEstado(filepath.Join(dir, "blockchain.json"), CarteiraValidador.Endereco)
	if err != nil {
		t.Fatal(err)
	}
	LimparEstado2PCMemoria()
	falha.Store(false)
	recuperarOperacoesEscrow()
	var op operacaoReserva
	if err = lerJSONDuravel(caminhoOperacao(id), &op); err != nil || op.Fase != "FINALIZADA" {
		t.Fatalf("recuperação: %v, fase %s", err, op.Fase)
	}
	if _, err = coordenarEscrow("pass", it, id, tx); err != nil {
		t.Fatal(err)
	}
	if CadeiaLocal.Estado().Saldo(p.Endereco) != 60 {
		t.Fatal("débito duplicado")
	}
	cs, _ = CarregarCaronas()
	if cs[0].Trechos[0].AssentosLivre != 0 {
		t.Fatal("assento incorreto")
	}
}
