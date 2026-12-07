package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"vaiJunto/blockchain"
)

// Ações TCP de reputação pública e auditoria independente.
const (
	AcaoAvaliarViagem        TipoAcao = "AVALIAR_VIAGEM"
	AcaoRegistrarAusencia    TipoAcao = "REGISTRAR_AUSENCIA"
	AcaoDenunciarUsuario     TipoAcao = "DENUNCIAR_USUARIO"
	AcaoAuditarUsuario       TipoAcao = "AUDITAR_USUARIO"
	AcaoAuditarItinerario    TipoAcao = "AUDITAR_ITINERARIO"
	AcaoListarCatalogoLedger TipoAcao = "LISTAR_CATALOGO_LEDGER"
)

type ParticipanteCatalogo struct {
	Endereco string `json:"endereco"`
	Email    string `json:"email,omitempty"`
	Papel    string `json:"papel,omitempty"`
}

type EscrowCatalogo struct {
	ReservaID      string                 `json:"reserva_id"`
	Status         string                 `json:"status"`
	ValorTotal     uint64                 `json:"valor_total"`
	HorarioPartida int64                  `json:"horario_partida,omitempty"`
	Concluido      bool                   `json:"concluido"`
	Cancelado      bool                   `json:"cancelado"`
	EuParticipo    bool                   `json:"eu_participo"`
	SouPassageiro  bool                   `json:"sou_passageiro"`
	SouMotorista   bool                   `json:"sou_motorista"`
	Participantes  []ParticipanteCatalogo `json:"participantes"`
}

type CatalogoLedger struct {
	MeuEndereco string                 `json:"meu_endereco"`
	Escrows     []EscrowCatalogo       `json:"escrows"`
	Usuarios    []ParticipanteCatalogo `json:"usuarios"`
}

type PayloadAuditarUsuario struct {
	Alvo string `json:"alvo"` // Endereço VJ-... ou e-mail do usuário
}

type PayloadAuditarItinerario struct {
	ReservaID string `json:"reserva_id"`
}

// TratarAcaoReputacaoEAuditoria processa transações assinadas de reputação (avaliação, ausência, denúncia)
// e consultas de auditoria independente diretamente sobre a blockchain local.
func TratarAcaoReputacaoEAuditoria(req MensagemRequisicao) (MensagemResposta, bool) {
	switch req.Acao {
	case AcaoAvaliarViagem:
		return acaoSubmeterReputacao(req, blockchain.TxAvaliar, "Avaliação registrada permanentemente na blockchain"), true
	case AcaoRegistrarAusencia:
		return acaoSubmeterReputacao(req, blockchain.TxRegistrarAusencia, "Ausência no embarque registrada permanentemente na blockchain"), true
	case AcaoDenunciarUsuario:
		return acaoSubmeterReputacao(req, blockchain.TxDenunciar, "Denúncia registrada permanentemente na blockchain"), true
	case AcaoAuditarUsuario:
		return acaoAuditarUsuario(req), true
	case AcaoAuditarItinerario:
		return acaoAuditarItinerario(req), true
	case AcaoListarCatalogoLedger:
		return acaoListarCatalogoLedger(req), true
	}
	return MensagemResposta{}, false
}

func acaoSubmeterReputacao(req MensagemRequisicao, tipoEsperado blockchain.TipoTransacao, msgSucesso string) MensagemResposta {
	if cadeiaIndisponivel() {
		return respostaFalha("Blockchain com estado indisponível neste servidor.")
	}
	var tx blockchain.Transacao
	if err := json.Unmarshal(req.Payload, &tx); err != nil {
		return respostaFalha("Transação de reputação inválida.")
	}
	if tx.Tipo != tipoEsperado {
		return respostaFalha(fmt.Sprintf("Tipo de transação incompatível: esperado %s.", tipoEsperado))
	}
	end, err := enderecoDoUsuario(req.Usuario)
	if err != nil {
		return respostaFalha("Carteira indisponível: " + err.Error())
	}
	if tx.Remetente != end {
		return respostaFalha("O remetente da transação não corresponde à carteira do usuário autenticado.")
	}

	muCadeia.Lock()
	defer muCadeia.Unlock()

	if err := sincronizarLedger(); err != nil {
		return respostaFalha(err.Error())
	}
	bloco, err := submeterTransacaoLocked(tx)
	if err != nil {
		return respostaFalha(mensagemErroReputacao(err))
	}

	RegistrarLog("[REPUTACAO] %s de %s gravada no bloco #%d (tx %s)", tipoEsperado, req.Usuario, bloco.Indice, tx.ID)
	return respostaOK(fmt.Sprintf("%s (bloco #%d).", msgSucesso, bloco.Indice), map[string]interface{}{
		"bloco_indice": bloco.Indice,
		"bloco_hash":   bloco.Hash,
		"transacao_id": tx.ID,
	})
}

func acaoAuditarUsuario(req MensagemRequisicao) MensagemResposta {
	if cadeiaIndisponivel() {
		return respostaFalha("Blockchain indisponível neste servidor.")
	}
	var p PayloadAuditarUsuario
	if len(req.Payload) > 0 {
		if err := json.Unmarshal(req.Payload, &p); err != nil {
			return respostaFalha("Payload de auditoria de usuário inválido.")
		}
	}
	// Sincronização best-effort: se outros servidores estiverem offline, audita pela cópia local validada!
	_ = sincronizarLedger()

	alvo := strings.TrimSpace(p.Alvo)
	if alvo == "" {
		alvo = req.Usuario
	}
	endereco := alvo
	if !strings.HasPrefix(alvo, blockchain.PrefixoEndereco) {
		end, err := enderecoDoUsuario(alvo)
		if err != nil {
			end, err = buscarEnderecoRemoto(alvo)
			if err != nil {
				return respostaFalha("Não foi possível resolver o e-mail para endereço (informe o endereço VJ-... para auditoria offline): " + err.Error())
			}
		}
		endereco = end
	}

	aud, err := CadeiaLocal.AuditarUsuario(endereco)
	if err != nil {
		return respostaFalha("Falha na auditoria do usuário: " + err.Error())
	}
	return respostaOK("Auditoria independente do usuário concluída.", aud)
}

func acaoAuditarItinerario(req MensagemRequisicao) MensagemResposta {
	if cadeiaIndisponivel() {
		return respostaFalha("Blockchain indisponível neste servidor.")
	}
	var p PayloadAuditarItinerario
	if err := json.Unmarshal(req.Payload, &p); err != nil || strings.TrimSpace(p.ReservaID) == "" {
		return respostaFalha("Informe o ID da reserva/itinerário para auditoria.")
	}
	// Best-effort sync: funciona mesmo se os servidores envolvidos na viagem estiverem offline!
	_ = sincronizarLedger()

	aud, err := CadeiaLocal.AuditarItinerario(strings.TrimSpace(p.ReservaID))
	if err != nil {
		return respostaFalha("Falha na auditoria do itinerário: " + err.Error())
	}
	return respostaOK("Auditoria independente do itinerário concluída.", aud)
}

func acaoListarCatalogoLedger(req MensagemRequisicao) MensagemResposta {
	if cadeiaIndisponivel() {
		return respostaFalha("Blockchain indisponível neste servidor.")
	}
	// Best-effort sync: funciona mesmo se outros servidores estiverem offline.
	_ = sincronizarLedger()

	meuEndereco, _ := enderecoDoUsuario(req.Usuario)
	snap := CadeiaLocal.Estado().Snapshot()
	mapaEmails := coletarUsuariosConsorcio()

	emissores := make(map[string]bool, len(snap.Emissores))
	for _, em := range snap.Emissores {
		emissores[em] = true
	}

	// Ordem cronológica de criação dos escrows na blockchain
	var ordemEscrows []string
	vistosEscrows := make(map[string]bool, len(snap.Escrows))
	for _, b := range CadeiaLocal.ObterBlocos() {
		for _, tx := range b.Transacoes {
			if tx.Tipo != blockchain.TxCriarEscrow {
				continue
			}
			var p blockchain.PayloadCriarEscrow
			if json.Unmarshal(tx.Payload, &p) == nil && p.ReservaID != "" && !vistosEscrows[p.ReservaID] {
				if _, ok := snap.Escrows[p.ReservaID]; ok {
					ordemEscrows = append(ordemEscrows, p.ReservaID)
					vistosEscrows[p.ReservaID] = true
				}
			}
		}
	}
	var restantes []string
	for id := range snap.Escrows {
		if !vistosEscrows[id] {
			restantes = append(restantes, id)
		}
	}
	sort.Strings(restantes)
	ordemEscrows = append(ordemEscrows, restantes...)

	participantesEmEscrow := make(map[string]bool)
	escrowsCat := make([]EscrowCatalogo, 0, len(ordemEscrows))
	for _, id := range ordemEscrows {
		esc := snap.Escrows[id]
		status := "ATIVA"
		if esc.Concluido {
			status = "CONCLUÍDA"
		} else if esc.Cancelado {
			if esc.CanceladoTardio {
				status = "CANCELADA TARDIA"
			} else {
				status = "CANCELADA"
			}
		}

		var parts []ParticipanteCatalogo
		vistosPart := make(map[string]bool)
		if esc.Passageiro != "" {
			participantesEmEscrow[esc.Passageiro] = true
			vistosPart[esc.Passageiro] = true
			parts = append(parts, ParticipanteCatalogo{
				Endereco: esc.Passageiro,
				Email:    mapaEmails[esc.Passageiro],
				Papel:    "Passageiro",
			})
		}
		souMotorista := false
		for _, tr := range esc.Trechos {
			if tr.Motorista == "" {
				continue
			}
			participantesEmEscrow[tr.Motorista] = true
			if tr.Motorista == meuEndereco {
				souMotorista = true
			}
			if !vistosPart[tr.Motorista] {
				vistosPart[tr.Motorista] = true
				parts = append(parts, ParticipanteCatalogo{
					Endereco: tr.Motorista,
					Email:    mapaEmails[tr.Motorista],
					Papel:    "Motorista",
				})
			}
		}
		souPassageiro := esc.Passageiro == meuEndereco
		escrowsCat = append(escrowsCat, EscrowCatalogo{
			ReservaID:      esc.ReservaID,
			Status:         status,
			ValorTotal:     esc.ValorTotal,
			HorarioPartida: esc.HorarioPartida,
			Concluido:      esc.Concluido,
			Cancelado:      esc.Cancelado,
			EuParticipo:    souPassageiro || souMotorista,
			SouPassageiro:  souPassageiro,
			SouMotorista:   souMotorista,
			Participantes:  parts,
		})
	}

	// Lista consolidada de usuários (local + peers online + participantes/saldos na blockchain)
	usuariosMap := make(map[string]ParticipanteCatalogo)
	adicionarUsuario := func(end string) {
		end = strings.TrimSpace(end)
		if end == "" {
			return
		}
		// Oculta contas técnicas de validadores/emissores, exceto se cadastrados como usuário ou participantes
		if emissores[end] && mapaEmails[end] == "" && !participantesEmEscrow[end] && end != meuEndereco {
			return
		}
		if _, ok := usuariosMap[end]; !ok {
			usuariosMap[end] = ParticipanteCatalogo{
				Endereco: end,
				Email:    mapaEmails[end],
			}
		}
	}
	if meuEndereco != "" {
		adicionarUsuario(meuEndereco)
	}
	for end := range mapaEmails {
		adicionarUsuario(end)
	}
	for end := range snap.Saldos {
		adicionarUsuario(end)
	}
	for end := range snap.Nonces {
		adicionarUsuario(end)
	}
	for end := range participantesEmEscrow {
		adicionarUsuario(end)
	}

	usuariosCat := make([]ParticipanteCatalogo, 0, len(usuariosMap))
	for _, u := range usuariosMap {
		usuariosCat = append(usuariosCat, u)
	}
	sort.Slice(usuariosCat, func(i, j int) bool {
		if usuariosCat[i].Endereco == meuEndereco {
			return true
		}
		if usuariosCat[j].Endereco == meuEndereco {
			return false
		}
		ki := strings.ToLower(usuariosCat[i].Email)
		kj := strings.ToLower(usuariosCat[j].Email)
		if ki != "" && kj == "" {
			return true
		}
		if ki == "" && kj != "" {
			return false
		}
		if ki != kj {
			return ki < kj
		}
		return usuariosCat[i].Endereco < usuariosCat[j].Endereco
	})

	return respostaOK("Catálogo do ledger carregado.", CatalogoLedger{
		MeuEndereco: meuEndereco,
		Escrows:     escrowsCat,
		Usuarios:    usuariosCat,
	})
}

func mensagemErroReputacao(err error) string {
	switch {
	case errors.Is(err, blockchain.ErrNotaInvalida):
		return "A nota deve ser um número inteiro de 1 a 5."
	case errors.Is(err, blockchain.ErrViagemNaoConcluida):
		return "A avaliação só é permitida após a viagem ser concluída."
	case errors.Is(err, blockchain.ErrReputacaoNaoAutorizada):
		return "Operação negada: somente participantes reais desta reserva (passageiro <-> motorista) podem registrar esta ocorrência."
	case errors.Is(err, blockchain.ErrAvaliacaoDuplicada):
		return "Você já avaliou este participante nesta reserva."
	case errors.Is(err, blockchain.ErrAusenciaJaRegistrada):
		return "Ausência já registrada para este usuário nesta reserva."
	case errors.Is(err, blockchain.ErrDenunciaDuplicada):
		return "Você já registrou uma denúncia contra este usuário nesta reserva."
	case errors.Is(err, blockchain.ErrMotivoObrigatorio):
		return "Informe o motivo da denúncia."
	case errors.Is(err, blockchain.ErrEscrowInexistente):
		return "Reserva/itinerário não encontrado na blockchain."
	case errors.Is(err, blockchain.ErrEscrowCancelado):
		return "Operação não permitida em reserva cancelada."
	}
	return mensagemErroToken(err)
}
