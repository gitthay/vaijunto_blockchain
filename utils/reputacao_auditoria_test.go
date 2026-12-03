package utils

import (
	"encoding/json"
	"testing"
	"time"

	"vaiJunto/blockchain"
)

func TestFluxoTCPReputacaoEAuditoria(t *testing.T) {
	prepararEmpresa(t, "empresaAudit")
	LimparEstado2PCMemoria()
	t.Cleanup(LimparEstado2PCMemoria)

	p := cadastrar(t, "pass_aud@x.com", "pass-aud")
	m := cadastrar(t, "mot_aud@x.com", "mot-aud")
	estranho := cadastrar(t, "estranho_aud@x.com", "estranho-aud")

	if r := chamar(t, AcaoRecarregarTokens, "pass_aud@x.com", PayloadRecarga{Valor: 200}); !r.Sucesso {
		t.Fatal(r.Mensagem)
	}

	// Cria carona no passado para concluir imediatamente
	chegada := time.Now().Add(-time.Minute)
	if err := SalvarCarona(Carona{
		ID:          "CAR-AUD-1",
		MotoristaID: "mot_aud@x.com",
		Ativa:       true,
		AssentosTot: 2,
		Trechos: []Trecho{{
			Origem:         "Salvador",
			Destino:        "Feira",
			Preco:          50,
			AssentosLivre:  2,
			HorarioPartida: chegada.Add(-time.Hour),
			HorarioChegada: chegada,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	it := Itinerario{Trechos: []ArestaTrecho{{CaronaID: "CAR-AUD-1", Origem: "Salvador", Destino: "Feira"}}}
	cot, err := CotarReservaTokens("pass_aud@x.com", it)
	if err != nil {
		t.Fatal(err)
	}
	txEsc, _ := blockchain.NovaTransacaoCriarEscrow(p, cot.Escrow, cot.Nonce, time.Now().Unix())
	res, err := ReservarComTokens("pass_aud@x.com", ReservaComTokens{Itinerario: it, Transacao: txEsc})
	if err != nil {
		t.Fatal(err)
	}

	// Conclui a viagem
	txConc, _ := blockchain.NovaTransacaoConcluirViagem(p, res.ID, 2, time.Now().Unix())
	rawConc, _ := json.Marshal(txConc)
	if resp := OperarEscrowReserva(MensagemRequisicao{Acao: AcaoConcluirViagem, Usuario: "pass_aud@x.com", Payload: rawConc}); !resp.Sucesso {
		t.Fatalf("conclusão falhou: %s", resp.Mensagem)
	}

	// 1. Estranho tenta avaliar -> rejeitado via handler TCP
	txFake, _ := blockchain.NovaTransacaoAvaliar(estranho, blockchain.PayloadAvaliar{
		ReservaID: res.ID, Alvo: m.Endereco, Nota: 1, Comentario: "falsa",
	}, 1, time.Now().Unix())
	rawFake, _ := json.Marshal(txFake)
	if resp, tratada := TratarAcaoReputacaoEAuditoria(MensagemRequisicao{Acao: AcaoAvaliarViagem, Usuario: "estranho_aud@x.com", Payload: rawFake}); !tratada || resp.Sucesso {
		t.Fatalf("avaliação falsa deveria falhar: tratada=%v resp=%+v", tratada, resp)
	}

	// 2. Passageiro real avalia motorista + registra denúncia
	txAv, _ := blockchain.NovaTransacaoAvaliar(p, blockchain.PayloadAvaliar{
		ReservaID: res.ID, Alvo: m.Endereco, Nota: 5, Comentario: "otima viagem",
	}, 3, time.Now().Unix())
	rawAv, _ := json.Marshal(txAv)
	if resp, tratada := TratarAcaoReputacaoEAuditoria(MensagemRequisicao{Acao: AcaoAvaliarViagem, Usuario: "pass_aud@x.com", Payload: rawAv}); !tratada || !resp.Sucesso {
		t.Fatalf("avaliação legítima falhou: %+v", resp)
	}

	txDen, _ := blockchain.NovaTransacaoDenunciar(p, blockchain.PayloadDenunciar{
		ReservaID: res.ID, Acusado: m.Endereco, Motivo: "som alto",
	}, 4, time.Now().Unix())
	rawDen, _ := json.Marshal(txDen)
	if resp, tratada := TratarAcaoReputacaoEAuditoria(MensagemRequisicao{Acao: AcaoDenunciarUsuario, Usuario: "pass_aud@x.com", Payload: rawDen}); !tratada || !resp.Sucesso {
		t.Fatalf("denúncia legítima falhou: %+v", resp)
	}

	// 3. Motorista registra ausência (em outro cenário seria antes; aqui testa o handler TCP)
	txAus, _ := blockchain.NovaTransacaoRegistrarAusencia(m, blockchain.PayloadRegistrarAusencia{
		ReservaID: res.ID, Ausente: p.Endereco, Motivo: "atraso no ponto",
	}, 1, time.Now().Unix())
	rawAus, _ := json.Marshal(txAus)
	if resp, tratada := TratarAcaoReputacaoEAuditoria(MensagemRequisicao{Acao: AcaoRegistrarAusencia, Usuario: "mot_aud@x.com", Payload: rawAus}); !tratada || !resp.Sucesso {
		t.Fatalf("ausência falhou: %+v", resp)
	}

	// 4. Auditoria independente de usuário por endereço VJ-...
	rawAudU, _ := json.Marshal(PayloadAuditarUsuario{Alvo: m.Endereco})
	respAudU, tratada := TratarAcaoReputacaoEAuditoria(MensagemRequisicao{Acao: AcaoAuditarUsuario, Usuario: "estranho_aud@x.com", Payload: rawAudU})
	if !tratada || !respAudU.Sucesso {
		t.Fatalf("auditoria de usuário falhou: %+v", respAudU)
	}
	var audU blockchain.AuditoriaUsuario
	if err := json.Unmarshal(respAudU.Payload, &audU); err != nil {
		t.Fatal(err)
	}
	if audU.SaldoLivre != 50 || audU.Reputacao.MediaNotas != 5 || audU.Reputacao.TotalDenuncias != 1 {
		t.Fatalf("auditoria de usuário inconsistente: %+v", audU)
	}

	// 5. Auditoria independente de itinerário
	rawAudI, _ := json.Marshal(PayloadAuditarItinerario{ReservaID: res.ID})
	respAudI, tratada := TratarAcaoReputacaoEAuditoria(MensagemRequisicao{Acao: AcaoAuditarItinerario, Usuario: "estranho_aud@x.com", Payload: rawAudI})
	if !tratada || !respAudI.Sucesso {
		t.Fatalf("auditoria de itinerário falhou: %+v", respAudI)
	}
	var audI blockchain.AuditoriaItinerario
	if err := json.Unmarshal(respAudI.Payload, &audI); err != nil {
		t.Fatal(err)
	}
	if audI.Escrow == nil || !audI.Escrow.Concluido || len(audI.Avaliacoes) != 1 || len(audI.Denuncias) != 1 || len(audI.Ausencias) != 1 {
		t.Fatalf("auditoria de itinerário inconsistente: %+v", audI)
	}
}
