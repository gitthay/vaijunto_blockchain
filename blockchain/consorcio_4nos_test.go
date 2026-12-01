package blockchain

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

// TestIntegracao4Nos_CicloEscrowSplitAtomicoSemLiderFixo valida o ciclo completo de uma viagem
// multi-trecho entre 4 empresas (emissão na A -> escrow proposto pela B -> conclusão/split pela C),
// comprovando que não existe líder fixo e que todos os motoristas recebem atomicamente.
func TestIntegracao4Nos_CicloEscrowSplitAtomicoSemLiderFixo(t *testing.T) {
	nos, emissorA := subirConsorcio4Nos(t)
	passageiro := GerarCarteiraDeterministica("passageiro-ana")
	motB := GerarCarteiraDeterministica("motorista-empB")
	motC := GerarCarteiraDeterministica("motorista-empC")
	motD := GerarCarteiraDeterministica("motorista-empD")

	// 1. Emissão de 300 tokens pela empresaA
	txEmit, err := NovaTransacaoEmissao(emissorA, passageiro.Endereco, 300, 1, 1767227000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]Transacao{txEmit}); err != nil {
		t.Fatalf("emissão na empresaA falhou: %v", err)
	}

	// 2. Criação de escrow multi-trecho (3 motoristas de empresas distintas) proposta pela empresaB!
	txEscrow, err := NovaTransacaoCriarEscrow(passageiro, PayloadCriarEscrow{
		ReservaID:  "RES-4NOS-001",
		ValorTotal: 180,
		Trechos: []PagamentoTrecho{
			{TrechoID: "T1-B", Motorista: motB.Endereco, Valor: 40},
			{TrechoID: "T2-C", Motorista: motC.Endereco, Valor: 60},
			{TrechoID: "T3-D", Motorista: motD.Endereco, Valor: 80},
		},
	}, 1, 1767227010)
	if err != nil {
		t.Fatal(err)
	}
	blocoEscrow, err := nos[1].consenso.ProporEConfirmarBloco([]Transacao{txEscrow})
	if err != nil {
		t.Fatalf("escrow proposto pela empresaB falhou: %v", err)
	}
	if len(blocoEscrow.Votos) != 4 {
		t.Fatalf("esperava 4 votos no bloco de escrow, obteve %d", len(blocoEscrow.Votos))
	}

	// Verifica saldo livre (120) e bloqueado (180) em todos os 4 nós
	for _, n := range nos {
		if got := n.cadeia.Estado().Saldo(passageiro.Endereco); got != 120 {
			t.Fatalf("%s: saldo livre esperado 120, obtido %d", n.id, got)
		}
		if got := n.cadeia.Estado().SaldoBloqueado(passageiro.Endereco); got != 180 {
			t.Fatalf("%s: saldo bloqueado esperado 180, obtido %d", n.id, got)
		}
	}

	// 3. Conclusão da viagem proposta pela empresaC -> split atômico para motB, motC e motD
	txConcluir, err := NovaTransacaoConcluirViagem(passageiro, "RES-4NOS-001", 2, 1767227020)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nos[2].consenso.ProporEConfirmarBloco([]Transacao{txConcluir}); err != nil {
		t.Fatalf("conclusão proposta pela empresaC falhou: %v", err)
	}

	raizRef := nos[0].cadeia.Estado().Raiz()
	for _, n := range nos {
		est := n.cadeia.Estado()
		if est.Raiz() != raizRef {
			t.Fatalf("%s: raiz de estado divergente após conclusão", n.id)
		}
		if est.Saldo(motB.Endereco) != 40 || est.Saldo(motC.Endereco) != 60 || est.Saldo(motD.Endereco) != 80 {
			t.Fatalf("%s: split atômico incorreto (B=%d, C=%d, D=%d)",
				n.id, est.Saldo(motB.Endereco), est.Saldo(motC.Endereco), est.Saldo(motD.Endereco))
		}
		if est.SaldoBloqueado(passageiro.Endereco) != 0 {
			t.Fatalf("%s: saldo bloqueado deveria ser 0 após conclusão", n.id)
		}
	}
}

// TestIntegracao4Nos_QuedaEmpresaAContinuidadeESincronizacao comprova que mesmo derrubando
// a empresaA (antigo líder), as empresas B, C e D mantêm quórum (3/4) operando normalmente
// (emissão, escrow, cancelamento com estorno e conclusão), e a empresaA ressincroniza ao voltar.
func TestIntegracao4Nos_QuedaEmpresaAContinuidadeESincronizacao(t *testing.T) {
	nos, _ := subirConsorcio4Nos(t)
	emissorB := nos[1].carteira
	passageiro := GerarCarteiraDeterministica("passageiro-pedro")
	motorista := GerarCarteiraDeterministica("motorista-joao")

	// Derruba a empresaA!
	nos[0].servidor.Close()

	// 1. EmpresaB emite 200 tokens para o passageiro com quórum 3/4 (B, C, D)
	txEmit, _ := NovaTransacaoEmissao(emissorB, passageiro.Endereco, 200, 1, 1767228000)
	b1, err := nos[1].consenso.ProporEConfirmarBloco([]Transacao{txEmit})
	if err != nil {
		t.Fatalf("emissão sem empresaA deveria passar com quórum 3/4: %v", err)
	}
	if len(b1.Votos) != 3 {
		t.Fatalf("esperava 3 votos (B, C, D), obteve %d", len(b1.Votos))
	}

	// 2. EmpresaC cria escrow de 90 tokens e depois cancela (estorno integral)
	txEsc1, _ := NovaTransacaoCriarEscrow(passageiro, PayloadCriarEscrow{
		ReservaID:  "RES-CANCEL-01",
		ValorTotal: 90,
		Trechos:    []PagamentoTrecho{{TrechoID: "T1", Motorista: motorista.Endereco, Valor: 90}},
	}, 1, 1767228010)
	if _, err := nos[2].consenso.ProporEConfirmarBloco([]Transacao{txEsc1}); err != nil {
		t.Fatalf("escrow na empresaC sem empresaA falhou: %v", err)
	}

	txCancel, _ := NovaTransacaoCancelarEscrow(passageiro, "RES-CANCEL-01", 2, 1767228020)
	if _, err := nos[3].consenso.ProporEConfirmarBloco([]Transacao{txCancel}); err != nil {
		t.Fatalf("cancelamento na empresaD sem empresaA falhou: %v", err)
	}

	// 3. EmpresaD cria segundo escrow de 70 tokens e conclui viagem
	txEsc2, _ := NovaTransacaoCriarEscrow(passageiro, PayloadCriarEscrow{
		ReservaID:  "RES-OK-02",
		ValorTotal: 70,
		Trechos:    []PagamentoTrecho{{TrechoID: "T2", Motorista: motorista.Endereco, Valor: 70}},
	}, 3, 1767228030)
	txConc2, _ := NovaTransacaoConcluirViagem(passageiro, "RES-OK-02", 4, 1767228040)
	if _, err := nos[3].consenso.ProporEConfirmarBloco([]Transacao{txEsc2, txConc2}); err != nil {
		t.Fatalf("bloco de escrow+conclusão na empresaD falhou: %v", err)
	}

	// 4. EmpresaA volta online e sincroniza toda a cadeia perdida automaticamente
	atualizou, err := nos[0].consenso.SincronizarComPeers()
	if err != nil || !atualizou {
		t.Fatalf("empresaA deveria sincronizar ao voltar online: atualizou=%v err=%v", atualizou, err)
	}

	// Todos os 4 nós devem ter altura 5, saldo passageiro=130, motorista=70 e mesma Raiz()
	raizB := nos[1].cadeia.Estado().Raiz()
	for _, n := range nos {
		if n.cadeia.Altura() != 5 {
			t.Fatalf("%s: altura esperada 5, obtida %d", n.id, n.cadeia.Altura())
		}
		est := n.cadeia.Estado()
		if est.Raiz() != raizB || est.Saldo(passageiro.Endereco) != 130 || est.Saldo(motorista.Endereco) != 70 {
			t.Fatalf("%s: estado divergente após sincronização (pass=%d, mot=%d)",
				n.id, est.Saldo(passageiro.Endereco), est.Saldo(motorista.Endereco))
		}
	}
}

// TestIntegracao4Nos_SimuladorInternoCargaConcorrente simula múltiplos passageiros concorrentes
// tentando gastar/reservar e até realizar gasto duplo simultâneo nos 4 nós do consórcio,
// validando conservação total da oferta de tokens e convergência determinística.
func TestIntegracao4Nos_SimuladorInternoCargaConcorrente(t *testing.T) {
	nos, emissorA := subirConsorcio4Nos(t)
	motorista := GerarCarteiraDeterministica("sim-motorista")

	const qtdPassageiros = 8
	passageiros := make([]*Carteira, qtdPassageiros)
	var txsEmissao []Transacao
	for i := 0; i < qtdPassageiros; i++ {
		passageiros[i] = GerarCarteiraDeterministica(fmt.Sprintf("sim-pass-%d", i))
		tx, err := NovaTransacaoEmissao(emissorA, passageiros[i].Endereco, 100, uint64(i+1), 1767229000+int64(i))
		if err != nil {
			t.Fatal(err)
		}
		txsEmissao = append(txsEmissao, tx)
	}
	if _, err := nos[0].consenso.ProporEConfirmarBloco(txsEmissao); err != nil {
		t.Fatalf("emissão inicial do simulador falhou: %v", err)
	}

	// Dispara 2 tentativas concorrentes de gastar os MESMOS 100 tokens para cada passageiro (gasto duplo!)
	var (
		wg        sync.WaitGroup
		sucessos  int64
		rejeicoes int64
	)
	for i := 0; i < qtdPassageiros; i++ {
		p := passageiros[i]
		for tentativa := 0; tentativa < 2; tentativa++ {
			wg.Add(1)
			go func(idx, tent int, cart *Carteira) {
				defer wg.Done()
				// Tenta enviar ambas com nonce 1 para nós diferentes (A/B/C/D)
				noAlvo := nos[(idx+tent)%len(nos)]
				tx, _ := NovaTransacaoCriarEscrow(cart, PayloadCriarEscrow{
					ReservaID:  fmt.Sprintf("RES-SIM-%d-%d", idx, tent),
					ValorTotal: 100,
					Trechos:    []PagamentoTrecho{{TrechoID: fmt.Sprintf("T-%d-%d", idx, tent), Motorista: motorista.Endereco, Valor: 100}},
				}, 1, 1767229100+int64(idx*10+tent))

				if _, err := noAlvo.consenso.ProporEConfirmarBloco([]Transacao{tx}); err == nil {
					atomic.AddInt64(&sucessos, 1)
				} else {
					atomic.AddInt64(&rejeicoes, 1)
				}
			}(i, tentativa, p)
		}
	}
	wg.Wait()

	// Sincroniza todos os 4 nós ao final da rajada concorrente
	for _, n := range nos {
		_, _ = n.consenso.SincronizarComPeers()
	}

	if sucessos == 0 || rejeicoes < int64(qtdPassageiros) {
		t.Fatalf("esperava bloqueio de todos os gastos duplos: sucessos=%d rejeicoes=%d", sucessos, rejeicoes)
	}

	// Conservação de tokens: soma(saldos livres) + soma(saldos bloqueados) == TotalEmitido (800)
	raizFinal := nos[0].cadeia.Estado().Raiz()
	for _, n := range nos {
		est := n.cadeia.Estado()
		if est.Raiz() != raizFinal {
			t.Fatalf("%s divergiu na raiz de estado após carga concorrente", n.id)
		}
		var somaLivre, somaBloq uint64
		for _, s := range est.Saldos() {
			somaLivre += s
		}
		for _, p := range passageiros {
			somaBloq += est.SaldoBloqueado(p.Endereco)
		}
		if somaLivre+somaBloq != est.TotalEmitido() {
			t.Fatalf("%s violou conservação de tokens: livre(%d)+bloq(%d) != emitido(%d)",
				n.id, somaLivre, somaBloq, est.TotalEmitido())
		}
	}
}

// TestIntegracao4Nos_AuditoriaIndependenteComNoOffline verifica que qualquer nó online
// consegue auditar o histórico completo de blocos e estado via HTTP sem depender de um nó offline.
func TestIntegracao4Nos_AuditoriaIndependenteComNoOffline(t *testing.T) {
	nos, emissorA := subirConsorcio4Nos(t)
	alice := GerarCarteiraDeterministica("auditoria-alice")

	tx, _ := NovaTransacaoEmissao(emissorA, alice.Endereco, 250, 1, 1767229500)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]Transacao{tx}); err != nil {
		t.Fatal(err)
	}

	// Desliga empresaA e audita direto pela empresaB via endpoints REST
	nos[0].servidor.Close()

	respCadeia, err := http.Get(nos[1].servidor.URL + "/api/blockchain/cadeia")
	if err != nil {
		t.Fatalf("falha ao auditar cadeia na empresaB: %v", err)
	}
	defer respCadeia.Body.Close()
	var blocos []Bloco
	if err := json.NewDecoder(respCadeia.Body).Decode(&blocos); err != nil {
		t.Fatalf("erro ao decodificar cadeia auditada: %v", err)
	}
	if len(blocos) != 2 {
		t.Fatalf("esperava 2 blocos na auditoria independente, obtido %d", len(blocos))
	}

	respEst, err := http.Get(nos[1].servidor.URL + "/api/blockchain/estado")
	if err != nil {
		t.Fatalf("falha ao auditar estado na empresaB: %v", err)
	}
	defer respEst.Body.Close()
	var snap SnapshotEstado
	if err := json.NewDecoder(respEst.Body).Decode(&snap); err != nil {
		t.Fatalf("erro ao decodificar snapshot de auditoria: %v", err)
	}
	if snap.Saldos[alice.Endereco] != 250 || snap.Altura != 2 {
		t.Fatalf("snapshot de auditoria divergente: saldo=%d altura=%d", snap.Saldos[alice.Endereco], snap.Altura)
	}
}
