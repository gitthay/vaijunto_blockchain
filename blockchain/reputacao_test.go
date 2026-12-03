package blockchain

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAvaliacaoValidaEMediaDeReputacao(t *testing.T) {
	em, pass, mot1 := carteiras(t)
	mot2 := GerarCarteiraDeterministica("mot2-rep")
	e := NovoEstado(em.Endereco)
	_ = e.AplicarTransacao(mustEmitir(t, em, pass.Endereco, 300, 1))

	// Cria e conclui viagem com 2 motoristas
	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:  "RES-REP-1",
		ValorTotal: 150,
		Trechos: []PagamentoTrecho{
			{TrechoID: "T1", Motorista: mot1.Endereco, Valor: 70},
			{TrechoID: "T2", Motorista: mot2.Endereco, Valor: 80},
		},
	}, 1, tsBase)
	txConc, _ := NovaTransacaoConcluirViagem(pass, "RES-REP-1", 2, tsBase+100)
	if err := e.AplicarTransacao(txEsc); err != nil {
		t.Fatal(err)
	}
	if err := e.AplicarTransacao(txConc); err != nil {
		t.Fatal(err)
	}

	// Passageiro avalia mot1 (nota 5) e mot2 (nota 3); mot1 avalia passageiro (nota 4)
	txAv1, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-REP-1", Alvo: mot1.Endereco, Nota: 5, Comentario: "excelente"}, 3, tsBase+200)
	txAv2, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-REP-1", Alvo: mot2.Endereco, Nota: 3, Comentario: "ok"}, 4, tsBase+201)
	txAv3, _ := NovaTransacaoAvaliar(mot1, PayloadAvaliar{ReservaID: "RES-REP-1", Alvo: pass.Endereco, Nota: 4, Comentario: "pontual"}, 1, tsBase+202)

	for _, tx := range []Transacao{txAv1, txAv2, txAv3} {
		if err := e.AplicarTransacao(tx); err != nil {
			t.Fatalf("avaliação válida rejeitada: %v", err)
		}
	}

	repMot1 := e.Reputacao(mot1.Endereco)
	if repMot1.TotalAvaliacoes != 1 || repMot1.MediaNotas != 5 {
		t.Fatalf("reputação mot1 incorreta: %+v", repMot1)
	}
	repPass := e.Reputacao(pass.Endereco)
	if repPass.TotalAvaliacoes != 1 || repPass.MediaNotas != 4 {
		t.Fatalf("reputação passageiro incorreta: %+v", repPass)
	}
}

func TestRejeitaAvaliacaoFalsaNaoParticipanteENaoConcluida(t *testing.T) {
	em, pass, mot := carteiras(t)
	estranho := GerarCarteiraDeterministica("estranho-rep")
	e := NovoEstado(em.Endereco)
	_ = e.AplicarTransacao(mustEmitir(t, em, pass.Endereco, 200, 1))

	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:  "RES-REP-2",
		ValorTotal: 80,
		Trechos:    []PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 80}},
	}, 1, tsBase)
	_ = e.AplicarTransacao(txEsc)

	// 1. Avaliar antes de concluir a viagem -> ErrViagemNaoConcluida
	txAntes, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-REP-2", Alvo: mot.Endereco, Nota: 5}, 2, tsBase+10)
	if err := e.AplicarTransacao(txAntes); !errors.Is(err, ErrViagemNaoConcluida) {
		t.Fatalf("deveria rejeitar avaliação antes da conclusão, obtido: %v", err)
	}

	// Conclui a viagem
	txConc, _ := NovaTransacaoConcluirViagem(pass, "RES-REP-2", 2, tsBase+20)
	_ = e.AplicarTransacao(txConc)

	// 2. Estranho que NÃO viajou tenta avaliar -> ErrReputacaoNaoAutorizada
	txEstranho, _ := NovaTransacaoAvaliar(estranho, PayloadAvaliar{ReservaID: "RES-REP-2", Alvo: mot.Endereco, Nota: 1, Comentario: "fake"}, 1, tsBase+30)
	if err := e.AplicarTransacao(txEstranho); !errors.Is(err, ErrReputacaoNaoAutorizada) {
		t.Fatalf("estranho não pode avaliar viagem que não participou, obtido: %v", err)
	}

	// 3. Autoavaliação -> ErrReputacaoNaoAutorizada
	txAuto, _ := NovaTransacaoAvaliar(mot, PayloadAvaliar{ReservaID: "RES-REP-2", Alvo: mot.Endereco, Nota: 5}, 1, tsBase+31)
	if err := e.AplicarTransacao(txAuto); !errors.Is(err, ErrReputacaoNaoAutorizada) {
		t.Fatalf("autoavaliação deveria ser rejeitada, obtido: %v", err)
	}

	// 4. Nota fora de 1..5 -> ErrNotaInvalida
	txNotaZero, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-REP-2", Alvo: mot.Endereco, Nota: 0}, 3, tsBase+32)
	if err := e.AplicarTransacao(txNotaZero); !errors.Is(err, ErrNotaInvalida) {
		t.Fatalf("nota 0 deveria ser rejeitada, obtido: %v", err)
	}

	// 5. Primeira avaliação passa, segunda duplicada falha -> ErrAvaliacaoDuplicada
	txOk, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-REP-2", Alvo: mot.Endereco, Nota: 2}, 3, tsBase+33)
	if err := e.AplicarTransacao(txOk); err != nil {
		t.Fatal(err)
	}
	txDup, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-REP-2", Alvo: mot.Endereco, Nota: 5}, 4, tsBase+34)
	if err := e.AplicarTransacao(txDup); !errors.Is(err, ErrAvaliacaoDuplicada) {
		t.Fatalf("avaliação duplicada deveria ser rejeitada, obtido: %v", err)
	}
}

func TestAusenciaEDenunciaParticipacaoRealEPersistencia(t *testing.T) {
	dir := t.TempDir()
	em, pass, mot := carteiras(t)
	estranho := GerarCarteiraDeterministica("estranho-denuncia")
	caminho := filepath.Join(dir, "blockchain.json")

	bc, err := NovaBlockchainComEstado(caminho, em.Endereco)
	if err != nil {
		t.Fatal(err)
	}
	add := func(tx Transacao) error {
		b, err := NovoBloco(bc.UltimoBloco(), []Transacao{tx}, "empresaA", em, tsBase+100)
		if err != nil {
			return err
		}
		return bc.AdicionarBloco(b)
	}

	_ = add(mustEmitir(t, em, pass.Endereco, 100, 1))
	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:  "RES-OCOR-1",
		ValorTotal: 50,
		Trechos:    []PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 50}},
	}, 1, tsBase)
	if err := add(txEsc); err != nil {
		t.Fatal(err)
	}

	// Estranho não pode registrar ausência nem denúncia
	txAusFake, _ := NovaTransacaoRegistrarAusencia(estranho, PayloadRegistrarAusencia{ReservaID: "RES-OCOR-1", Ausente: pass.Endereco}, 1, tsBase+10)
	if err := add(txAusFake); !errors.Is(err, ErrReputacaoNaoAutorizada) {
		t.Fatalf("estranho não pode registrar ausência, obtido: %v", err)
	}
	txDenSemMotivo, _ := NovaTransacaoDenunciar(pass, PayloadDenunciar{ReservaID: "RES-OCOR-1", Acusado: mot.Endereco, Motivo: "   "}, 2, tsBase+11)
	if err := add(txDenSemMotivo); !errors.Is(err, ErrMotivoObrigatorio) {
		t.Fatalf("denúncia sem motivo deveria falhar, obtido: %v", err)
	}

	// Motorista registra ausência do passageiro e passageiro registra denúncia
	txAus, _ := NovaTransacaoRegistrarAusencia(mot, PayloadRegistrarAusencia{ReservaID: "RES-OCOR-1", Ausente: pass.Endereco, Motivo: "não compareceu ao embarque"}, 1, tsBase+12)
	txDen, _ := NovaTransacaoDenunciar(pass, PayloadDenunciar{ReservaID: "RES-OCOR-1", Acusado: mot.Endereco, Motivo: "direção perigosa"}, 2, tsBase+13)
	if err := add(txAus); err != nil {
		t.Fatal(err)
	}
	if err := add(txDen); err != nil {
		t.Fatal(err)
	}

	// Duplicatas devem ser rejeitadas
	txAusDup, _ := NovaTransacaoRegistrarAusencia(mot, PayloadRegistrarAusencia{ReservaID: "RES-OCOR-1", Ausente: pass.Endereco}, 2, tsBase+14)
	if err := add(txAusDup); !errors.Is(err, ErrAusenciaJaRegistrada) {
		t.Fatalf("ausência duplicada deveria falhar, obtido: %v", err)
	}
	txDenDup, _ := NovaTransacaoDenunciar(pass, PayloadDenunciar{ReservaID: "RES-OCOR-1", Acusado: mot.Endereco, Motivo: "outra"}, 3, tsBase+15)
	if err := add(txDenDup); !errors.Is(err, ErrDenunciaDuplicada) {
		t.Fatalf("denúncia duplicada deveria falhar, obtido: %v", err)
	}

	// Recarrega do disco e verifica permanência imutável
	bc2, err := NovaBlockchainComEstado(caminho, em.Endereco)
	if err != nil {
		t.Fatal(err)
	}
	if repPass := bc2.Estado().Reputacao(pass.Endereco); repPass.TotalAusencias != 1 {
		t.Fatalf("ausência não persistiu após recarga: %+v", repPass)
	}
	if repMot := bc2.Estado().Reputacao(mot.Endereco); repMot.TotalDenuncias != 1 {
		t.Fatalf("denúncia não persistiu após recarga: %+v", repMot)
	}
}

func TestReputacaoPublicaNoConsorcio4NosComMigracaoDeEmpresa(t *testing.T) {
	nos, emissorA := subirConsorcio4Nos(t)
	pass := GerarCarteiraDeterministica("pass-cons-rep")
	motRuim := GerarCarteiraDeterministica("mot-ruim-migra")

	txEmit, _ := NovaTransacaoEmissao(emissorA, pass.Endereco, 200, 1, tsBase)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]Transacao{txEmit}); err != nil {
		t.Fatal(err)
	}

	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:  "RES-MIGRA-1",
		ValorTotal: 60,
		Trechos:    []PagamentoTrecho{{TrechoID: "T1", Motorista: motRuim.Endereco, Valor: 60}},
	}, 1, tsBase+10)
	txConc, _ := NovaTransacaoConcluirViagem(pass, "RES-MIGRA-1", 2, tsBase+20)
	if _, err := nos[1].consenso.ProporEConfirmarBloco([]Transacao{txEsc, txConc}); err != nil {
		t.Fatal(err)
	}

	// Passageiro na empresaA lança avaliação negativa (nota 1) e denúncia contra motRuim
	txAv, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-MIGRA-1", Alvo: motRuim.Endereco, Nota: 1, Comentario: "muito atraso"}, 3, tsBase+30)
	txDen, _ := NovaTransacaoDenunciar(pass, PayloadDenunciar{ReservaID: "RES-MIGRA-1", Acusado: motRuim.Endereco, Motivo: "cobrança indevida"}, 4, tsBase+31)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]Transacao{txAv, txDen}); err != nil {
		t.Fatal(err)
	}

	// Mesmo se motRuim migrar para a empresaD (nó 3) e a empresaB cair, empresaD enxerga
	// o histórico negativo completo vinculado ao endereço VJ-... dele!
	nos[1].servidor.Close()
	repNaEmpresaD := nos[3].cadeia.Estado().Reputacao(motRuim.Endereco)
	if repNaEmpresaD.TotalAvaliacoes != 1 || repNaEmpresaD.MediaNotas != 1 || repNaEmpresaD.TotalDenuncias != 1 {
		t.Fatalf("empresaD deveria enxergar reputação completa do motorista migrado: %+v", repNaEmpresaD)
	}
}
