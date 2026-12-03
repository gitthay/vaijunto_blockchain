package blockchain

import (
	"errors"
	"testing"
)

func TestCancelamentoNoPrazoDevolucaoIntegral(t *testing.T) {
	em, pass, mot := carteiras(t)
	e := NovoEstado(em.Endereco)
	_ = e.AplicarTransacao(mustEmitir(t, em, pass.Endereco, 200, 1))

	horarioPartida := int64(1767300000)
	// Cria escrow 72h antes da partida
	txEsc, err := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:      "RES-PRAZO-1",
		ValorTotal:     100,
		HorarioPartida: horarioPartida,
		Trechos:        []PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 100}},
	}, 1, horarioPartida-72*3600)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.AplicarTransacao(txEsc); err != nil {
		t.Fatalf("escrow válido falhou: %v", err)
	}

	// Cancela 48h antes da partida (dentro do prazo gratuito de 24h)
	txCanc, _ := NovaTransacaoCancelarEscrow(pass, "RES-PRAZO-1", 2, horarioPartida-48*3600)
	if err := e.AplicarTransacao(txCanc); err != nil {
		t.Fatalf("cancelamento no prazo falhou: %v", err)
	}

	if e.Saldo(pass.Endereco) != 200 || e.Saldo(mot.Endereco) != 0 {
		t.Fatalf("esperava devolução integral (pass=200, mot=0), obtido pass=%d mot=%d",
			e.Saldo(pass.Endereco), e.Saldo(mot.Endereco))
	}
	if len(e.OcorrenciasCancelamentoPorUsuario(pass.Endereco)) != 0 {
		t.Fatalf("cancelamento no prazo não deve gerar ocorrência negativa")
	}
}

func TestCancelamentoTardioRetencaoProporcionalEOcorrencia(t *testing.T) {
	em, pass, mot1 := carteiras(t)
	mot2 := GerarCarteiraDeterministica("mot2")
	e := NovoEstado(em.Endereco)
	_ = e.AplicarTransacao(mustEmitir(t, em, pass.Endereco, 500, 1))

	horarioPartida := int64(1767400000)
	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:      "RES-TARDIO-1",
		ValorTotal:     300,
		HorarioPartida: horarioPartida,
		Trechos: []PagamentoTrecho{
			{TrechoID: "T1", Motorista: mot1.Endereco, Valor: 100},
			{TrechoID: "T2", Motorista: mot2.Endereco, Valor: 200},
		},
	}, 1, horarioPartida-48*3600)
	if err := e.AplicarTransacao(txEsc); err != nil {
		t.Fatal(err)
	}

	// Cancela 2h antes da partida (TARDIO: dentro das 24h -> 30% retido para motoristas, 70% devolvido)
	txCanc, _ := NovaTransacaoCancelarEscrow(pass, "RES-TARDIO-1", 2, horarioPartida-2*3600)
	if err := e.AplicarTransacao(txCanc); err != nil {
		t.Fatalf("cancelamento tardio falhou: %v", err)
	}

	// Retenção: mot1 recebe 30% de 100 = 30; mot2 recebe 30% de 200 = 60; total retido = 90
	// Passageiro tinha 200 livre + 210 devolvido = 410
	if e.Saldo(mot1.Endereco) != 30 || e.Saldo(mot2.Endereco) != 60 || e.Saldo(pass.Endereco) != 410 {
		t.Fatalf("distribuição tardia incorreta: pass=%d mot1=%d mot2=%d",
			e.Saldo(pass.Endereco), e.Saldo(mot1.Endereco), e.Saldo(mot2.Endereco))
	}

	// Conservação de oferta total: 410 + 30 + 60 == 500
	if e.Saldo(pass.Endereco)+e.Saldo(mot1.Endereco)+e.Saldo(mot2.Endereco) != e.TotalEmitido() {
		t.Fatalf("oferta total de tokens não foi conservada")
	}

	ocs := e.OcorrenciasCancelamentoPorUsuario(pass.Endereco)
	if len(ocs) != 1 || ocs[0].Tipo != TipoOcorrenciaCancelamentoTardio || ocs[0].ValorRetido != 90 {
		t.Fatalf("ocorrência de cancelamento tardio não registrada corretamente: %+v", ocs)
	}

	esc, _ := e.Escrow("RES-TARDIO-1")
	if !esc.Cancelado || !esc.CanceladoTardio || esc.ValorRetido != 90 || esc.ValorDevolvido != 210 {
		t.Fatalf("metadados do escrow cancelado incorretos: %+v", esc)
	}
}

func TestCancelamentoPeloMotoristaDevolucaoIntegralEOcorrencia(t *testing.T) {
	em, pass, mot := carteiras(t)
	e := NovoEstado(em.Endereco)
	_ = e.AplicarTransacao(mustEmitir(t, em, pass.Endereco, 150, 1))

	horarioPartida := int64(1767500000)
	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:      "RES-MOT-1",
		ValorTotal:     100,
		HorarioPartida: horarioPartida,
		Trechos:        []PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 100}},
	}, 1, horarioPartida-10*3600)
	if err := e.AplicarTransacao(txEsc); err != nil {
		t.Fatal(err)
	}

	// Motorista cancela mesmo faltando 1h para a partida -> passageiro recebe 100% e ocorrência vai pro motorista
	txCancMot, _ := NovaTransacaoCancelarEscrow(mot, "RES-MOT-1", 1, horarioPartida-3600)
	if err := e.AplicarTransacao(txCancMot); err != nil {
		t.Fatalf("cancelamento pelo motorista falhou: %v", err)
	}

	if e.Saldo(pass.Endereco) != 150 || e.Saldo(mot.Endereco) != 0 {
		t.Fatalf("passageiro deveria receber 100%% de volta: pass=%d mot=%d",
			e.Saldo(pass.Endereco), e.Saldo(mot.Endereco))
	}
	ocsMot := e.OcorrenciasCancelamentoPorUsuario(mot.Endereco)
	if len(ocsMot) != 1 || ocsMot[0].Tipo != TipoOcorrenciaCancelamentoMotorista {
		t.Fatalf("ocorrência do motorista não registrada: %+v", ocsMot)
	}
	if len(e.OcorrenciasCancelamentoPorUsuario(pass.Endereco)) != 0 {
		t.Fatalf("passageiro não deve ser penalizado quando o motorista cancela")
	}
}

func TestCancelamentoTerceiroNaoAutorizadoRejeitado(t *testing.T) {
	em, pass, mot := carteiras(t)
	intruso := GerarCarteiraDeterministica("intruso")
	e := NovoEstado(em.Endereco)
	_ = e.AplicarTransacao(mustEmitir(t, em, pass.Endereco, 100, 1))

	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:      "RES-AUTH-1",
		ValorTotal:     50,
		HorarioPartida: 1767600000,
		Trechos:        []PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 50}},
	}, 1, 1767500000)
	_ = e.AplicarTransacao(txEsc)

	txIntruso, _ := NovaTransacaoCancelarEscrow(intruso, "RES-AUTH-1", 1, 1767550000)
	if err := e.AplicarTransacao(txIntruso); !errors.Is(err, ErrEscrowNaoAutorizado) {
		t.Fatalf("terceiro não autorizado deveria receber ErrEscrowNaoAutorizado, obtido: %v", err)
	}
}

func TestCancelamentoTardioNoConsorcio4NosConsensual(t *testing.T) {
	nos, emissorA := subirConsorcio4Nos(t)
	pass := GerarCarteiraDeterministica("pass-rede-canc")
	motB := GerarCarteiraDeterministica("motB-rede-canc")
	motC := GerarCarteiraDeterministica("motC-rede-canc")

	txEmit, _ := NovaTransacaoEmissao(emissorA, pass.Endereco, 300, 1, 1767700000)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]Transacao{txEmit}); err != nil {
		t.Fatal(err)
	}

	// HorarioPartida no passado/próximo em relação ao time.Now() dos blocos -> garante cancelamento TARDIO
	horarioPartida := int64(1767700500)
	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:      "RES-REDE-TARDIO",
		ValorTotal:     200,
		HorarioPartida: horarioPartida,
		Trechos: []PagamentoTrecho{
			{TrechoID: "T1", Motorista: motB.Endereco, Valor: 100},
			{TrechoID: "T2", Motorista: motC.Endereco, Valor: 100},
		},
	}, 1, 1767700001)
	if _, err := nos[1].consenso.ProporEConfirmarBloco([]Transacao{txEsc}); err != nil {
		t.Fatal(err)
	}

	// Cancelamento submetido pela empresaC -> todos os 4 nós aplicam a mesma regra de 30%/70%
	txCanc, _ := NovaTransacaoCancelarEscrow(pass, "RES-REDE-TARDIO", 2, 1767700002)
	if _, err := nos[2].consenso.ProporEConfirmarBloco([]Transacao{txCanc}); err != nil {
		t.Fatalf("cancelamento tardio na rede falhou: %v", err)
	}

	raizRef := nos[0].cadeia.Estado().Raiz()
	for _, n := range nos {
		est := n.cadeia.Estado()
		if est.Raiz() != raizRef {
			t.Fatalf("%s divergiu na raiz de estado após cancelamento tardio", n.id)
		}
		if est.Saldo(motB.Endereco) != 30 || est.Saldo(motC.Endereco) != 30 || est.Saldo(pass.Endereco) != 240 {
			t.Fatalf("%s: saldos incorretos após cancelamento tardio (pass=%d motB=%d motC=%d)",
				n.id, est.Saldo(pass.Endereco), est.Saldo(motB.Endereco), est.Saldo(motC.Endereco))
		}
		if len(est.OcorrenciasCancelamentoPorUsuario(pass.Endereco)) != 1 {
			t.Fatalf("%s não registrou ocorrência de cancelamento tardio", n.id)
		}
	}
}
