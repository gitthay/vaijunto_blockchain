package blockchain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// EventoAuditoria representa uma entrada imutável da linha do tempo na blockchain
// associada a um usuário ou a um itinerário/reserva.
type EventoAuditoria struct {
	BlocoIndice    uint64          `json:"bloco_indice"`
	BlocoHash      string          `json:"bloco_hash"`
	BlocoTimestamp int64           `json:"bloco_timestamp"`
	TransacaoID    string          `json:"transacao_id"`
	Tipo           TipoTransacao   `json:"tipo"`
	Remetente      string          `json:"remetente"`
	Nonce          uint64          `json:"nonce"`
	Payload        json.RawMessage `json:"payload"`
}

// AuditoriaUsuario consolida saldo, reputação e todo o histórico de transações
// de um endereço VJ-... diretamente a partir da blockchain local (sem consultar outras empresas).
type AuditoriaUsuario struct {
	Endereco       string            `json:"endereco"`
	SaldoLivre     uint64            `json:"saldo_livre"`
	SaldoBloqueado uint64            `json:"saldo_bloqueado"`
	NonceAtual     uint64            `json:"nonce_atual"`
	AlturaCadeia   int               `json:"altura_cadeia"`
	HashTopo       string            `json:"hash_topo"`
	RaizEstado     string            `json:"raiz_estado"`
	Reputacao      ResumoReputacao   `json:"reputacao"`
	Historico      []EventoAuditoria `json:"historico"`
}

// AuditoriaItinerario consolida o ciclo completo de uma reserva/itinerário (escrow,
// pagamentos por trecho, conclusão ou cancelamento, avaliações, ausências e denúncias)
// diretamente a partir da blockchain local.
type AuditoriaItinerario struct {
	ReservaID     string                   `json:"reserva_id"`
	Escrow        *Escrow                  `json:"escrow,omitempty"`
	AlturaCadeia  int                      `json:"altura_cadeia"`
	HashTopo      string                   `json:"hash_topo"`
	Avaliacoes    []RegistroAvaliacao      `json:"avaliacoes,omitempty"`
	Ausencias     []RegistroAusencia       `json:"ausencias,omitempty"`
	Denuncias     []RegistroDenuncia       `json:"denuncias,omitempty"`
	Cancelamentos []OcorrenciaCancelamento `json:"cancelamentos,omitempty"`
	Historico     []EventoAuditoria        `json:"historico"`
}

// AuditarUsuario constrói o relatório de auditoria independente de um usuário (VJ-...)
// usando exclusivamente a cópia local validada da blockchain.
func (bc *Blockchain) AuditarUsuario(endereco string) (AuditoriaUsuario, error) {
	endereco = strings.TrimSpace(endereco)
	if err := validarFormatoEndereco(endereco); err != nil {
		return AuditoriaUsuario{}, fmt.Errorf("endereço inválido para auditoria: %w", err)
	}

	est := bc.Estado()
	if est == nil {
		return AuditoriaUsuario{}, errors.New("máquina de estado não habilitada nesta blockchain")
	}

	blocos := bc.ObterBlocos()
	topo := blocos[len(blocos)-1]

	aud := AuditoriaUsuario{
		Endereco:       endereco,
		SaldoLivre:     est.Saldo(endereco),
		SaldoBloqueado: est.SaldoBloqueado(endereco),
		NonceAtual:     est.NonceAtual(endereco),
		AlturaCadeia:   len(blocos),
		HashTopo:       topo.Hash,
		RaizEstado:     est.Raiz(),
		Reputacao:      est.Reputacao(endereco),
		Historico:      []EventoAuditoria{},
	}

	for _, b := range blocos {
		for _, tx := range b.Transacoes {
			if transacaoEnvolveUsuario(tx, endereco) {
				aud.Historico = append(aud.Historico, EventoAuditoria{
					BlocoIndice:    b.Indice,
					BlocoHash:      b.Hash,
					BlocoTimestamp: b.Timestamp,
					TransacaoID:    tx.ID,
					Tipo:           tx.Tipo,
					Remetente:      tx.Remetente,
					Nonce:          tx.Nonce,
					Payload:        tx.Payload,
				})
			}
		}
	}

	return aud, nil
}

// AuditarItinerario constrói o relatório completo e auditável de uma reserva/itinerário
// usando exclusivamente a cópia local validada da blockchain.
func (bc *Blockchain) AuditarItinerario(reservaID string) (AuditoriaItinerario, error) {
	reservaID = strings.TrimSpace(reservaID)
	if !idValido(reservaID) {
		return AuditoriaItinerario{}, errors.New("reserva_id inválido para auditoria")
	}

	est := bc.Estado()
	if est == nil {
		return AuditoriaItinerario{}, errors.New("máquina de estado não habilitada nesta blockchain")
	}

	blocos := bc.ObterBlocos()
	topo := blocos[len(blocos)-1]

	aud := AuditoriaItinerario{
		ReservaID:    reservaID,
		AlturaCadeia: len(blocos),
		HashTopo:     topo.Hash,
		Historico:    []EventoAuditoria{},
	}

	if esc, ok := est.Escrow(reservaID); ok {
		aud.Escrow = &esc
	}

	snap := est.Snapshot()
	for _, a := range snap.Avaliacoes {
		if a.ReservaID == reservaID {
			aud.Avaliacoes = append(aud.Avaliacoes, a)
		}
	}
	for _, a := range snap.Ausencias {
		if a.ReservaID == reservaID {
			aud.Ausencias = append(aud.Ausencias, a)
		}
	}
	for _, d := range snap.Denuncias {
		if d.ReservaID == reservaID {
			aud.Denuncias = append(aud.Denuncias, d)
		}
	}
	for _, c := range snap.OcorrenciasCancelamento {
		if c.ReservaID == reservaID {
			aud.Cancelamentos = append(aud.Cancelamentos, c)
		}
	}

	for _, b := range blocos {
		for _, tx := range b.Transacoes {
			if transacaoPertenceAReserva(tx, reservaID) {
				aud.Historico = append(aud.Historico, EventoAuditoria{
					BlocoIndice:    b.Indice,
					BlocoHash:      b.Hash,
					BlocoTimestamp: b.Timestamp,
					TransacaoID:    tx.ID,
					Tipo:           tx.Tipo,
					Remetente:      tx.Remetente,
					Nonce:          tx.Nonce,
					Payload:        tx.Payload,
				})
			}
		}
	}

	if aud.Escrow == nil && len(aud.Historico) == 0 {
		return AuditoriaItinerario{}, fmt.Errorf("%w: %s", ErrEscrowInexistente, reservaID)
	}

	return aud, nil
}

func transacaoEnvolveUsuario(tx Transacao, endereco string) bool {
	if tx.Remetente == endereco {
		return true
	}
	switch tx.Tipo {
	case TxEmitirTokens:
		var p PayloadEmitirTokens
		if json.Unmarshal(tx.Payload, &p) == nil && p.Destinatario == endereco {
			return true
		}
	case TxTransferirTokens:
		var p PayloadTransferirTokens
		if json.Unmarshal(tx.Payload, &p) == nil && p.Destinatario == endereco {
			return true
		}
	case TxCriarEscrow:
		var p PayloadCriarEscrow
		if json.Unmarshal(tx.Payload, &p) == nil {
			for _, t := range p.Trechos {
				if t.Motorista == endereco {
					return true
				}
			}
		}
	case TxAvaliar:
		var p PayloadAvaliar
		if json.Unmarshal(tx.Payload, &p) == nil && p.Alvo == endereco {
			return true
		}
	case TxRegistrarAusencia:
		var p PayloadRegistrarAusencia
		if json.Unmarshal(tx.Payload, &p) == nil && p.Ausente == endereco {
			return true
		}
	case TxDenunciar:
		var p PayloadDenunciar
		if json.Unmarshal(tx.Payload, &p) == nil && p.Acusado == endereco {
			return true
		}
	}
	return false
}

func transacaoPertenceAReserva(tx Transacao, reservaID string) bool {
	var campo struct {
		ReservaID string `json:"reserva_id"`
	}
	if json.Unmarshal(tx.Payload, &campo) == nil && campo.ReservaID == reservaID {
		return true
	}
	return false
}
