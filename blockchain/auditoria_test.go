package blockchain

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

// TestAuditoriaCompletaDeUsuarioEItinerarioComEmpresasOffline comprova o requisito do PDF:
// qualquer participante do consórcio consegue auditar o histórico completo de um itinerário,
// de um saldo ou de um usuário sem depender dos servidores das empresas envolvidas.
func TestAuditoriaCompletaDeUsuarioEItinerarioComEmpresasOffline(t *testing.T) {
	nos, emissorA := subirConsorcio4Nos(t)
	pass := GerarCarteiraDeterministica("aud-pass-A")
	motB := GerarCarteiraDeterministica("aud-mot-B")
	motC := GerarCarteiraDeterministica("aud-mot-C")

	// 1. Emissão + Escrow multi-trecho + Conclusão + Avaliação + Denúncia
	txEmit, _ := NovaTransacaoEmissao(emissorA, pass.Endereco, 400, 1, tsBase)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]Transacao{txEmit}); err != nil {
		t.Fatal(err)
	}

	txEsc, _ := NovaTransacaoCriarEscrow(pass, PayloadCriarEscrow{
		ReservaID:  "RES-AUD-999",
		ValorTotal: 150,
		Trechos: []PagamentoTrecho{
			{TrechoID: "T1", Motorista: motB.Endereco, Valor: 60},
			{TrechoID: "T2", Motorista: motC.Endereco, Valor: 90},
		},
	}, 1, tsBase+10)
	txConc, _ := NovaTransacaoConcluirViagem(pass, "RES-AUD-999", 2, tsBase+20)
	if _, err := nos[1].consenso.ProporEConfirmarBloco([]Transacao{txEsc, txConc}); err != nil {
		t.Fatal(err)
	}

	txAv, _ := NovaTransacaoAvaliar(pass, PayloadAvaliar{ReservaID: "RES-AUD-999", Alvo: motB.Endereco, Nota: 5, Comentario: "excelente"}, 3, tsBase+30)
	txDen, _ := NovaTransacaoDenunciar(pass, PayloadDenunciar{ReservaID: "RES-AUD-999", Acusado: motC.Endereco, Motivo: "atraso grave"}, 4, tsBase+31)
	if _, err := nos[2].consenso.ProporEConfirmarBloco([]Transacao{txAv, txDen}); err != nil {
		t.Fatal(err)
	}

	// 2. Desliga empresaA, empresaB e empresaC (TODAS as empresas envolvidas na viagem ficam offline!)
	nos[0].servidor.Close()
	nos[1].servidor.Close()
	nos[2].servidor.Close()

	// 3. Audita o itinerário completo diretamente na empresaD via HTTP REST
	respIt, err := http.Get(nos[3].servidor.URL + "/api/blockchain/auditoria/itinerario?reserva_id=" + url.QueryEscape("RES-AUD-999"))
	if err != nil || respIt.StatusCode != http.StatusOK {
		t.Fatalf("auditoria de itinerário na empresaD falhou: err=%v status=%v", err, respIt)
	}
	defer respIt.Body.Close()
	var audIt AuditoriaItinerario
	if err := json.NewDecoder(respIt.Body).Decode(&audIt); err != nil {
		t.Fatal(err)
	}
	if audIt.Escrow == nil || !audIt.Escrow.Concluido || len(audIt.Escrow.Trechos) != 2 {
		t.Fatalf("escrow auditado incompleto: %+v", audIt.Escrow)
	}
	if len(audIt.Avaliacoes) != 1 || len(audIt.Denuncias) != 1 || len(audIt.Historico) != 4 {
		t.Fatalf("histórico/ocorrências do itinerário incompletos: av=%d den=%d hist=%d",
			len(audIt.Avaliacoes), len(audIt.Denuncias), len(audIt.Historico))
	}

	// 4. Audita usuário (motC) diretamente na empresaD via HTTP REST
	respUs, err := http.Get(nos[3].servidor.URL + "/api/blockchain/auditoria/usuario?endereco=" + url.QueryEscape(motC.Endereco))
	if err != nil || respUs.StatusCode != http.StatusOK {
		t.Fatalf("auditoria de usuário na empresaD falhou: err=%v status=%v", err, respUs)
	}
	defer respUs.Body.Close()
	var audUs AuditoriaUsuario
	if err := json.NewDecoder(respUs.Body).Decode(&audUs); err != nil {
		t.Fatal(err)
	}
	if audUs.SaldoLivre != 90 || audUs.Reputacao.TotalDenuncias != 1 || len(audUs.Historico) != 2 {
		t.Fatalf("auditoria de usuário incorreta: saldo=%d den=%d hist=%d",
			audUs.SaldoLivre, audUs.Reputacao.TotalDenuncias, len(audUs.Historico))
	}
}
