package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"vaiJunto/blockchain"
)

// Ações TCP de reputação pública e auditoria independente.
const (
	AcaoAvaliarViagem     TipoAcao = "AVALIAR_VIAGEM"
	AcaoRegistrarAusencia TipoAcao = "REGISTRAR_AUSENCIA"
	AcaoDenunciarUsuario  TipoAcao = "DENUNCIAR_USUARIO"
	AcaoAuditarUsuario    TipoAcao = "AUDITAR_USUARIO"
	AcaoAuditarItinerario TipoAcao = "AUDITAR_ITINERARIO"
)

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
