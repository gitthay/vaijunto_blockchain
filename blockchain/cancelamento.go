package blockchain

import (
	"fmt"
	"math"
)

// Regras consensuais de cancelamento acordadas pelo consórcio VaiJunto.
// Executadas de forma determinística pela máquina de estados em todos os nós da rede.
const (
	// PrazoCancelamentoGratuitoSegundos define a janela (24h) antes da partida
	// na qual o passageiro pode cancelar com devolução integral e sem ocorrência.
	PrazoCancelamentoGratuitoSegundos = int64(24 * 3600)

	// PercentualRetencaoCancelamentoTardio define a retenção (30%) aplicada ao
	// cancelamento tardio do passageiro, distribuída proporcionalmente aos motoristas.
	PercentualRetencaoCancelamentoTardio = uint64(30)

	TipoOcorrenciaCancelamentoTardio    = "CANCELAMENTO_TARDIO"
	TipoOcorrenciaCancelamentoMotorista = "CANCELAMENTO_MOTORISTA"
)

// OcorrenciaCancelamento é um registro público e imutável no ledger vinculado ao endereço
// criptográfico do usuário responsável por um cancelamento penalizado.
type OcorrenciaCancelamento struct {
	ReservaID      string `json:"reserva_id"`
	Usuario        string `json:"usuario"`
	Tipo           string `json:"tipo"`
	Timestamp      int64  `json:"timestamp"`
	ValorRetido    uint64 `json:"valor_retido"`
	ValorDevolvido uint64 `json:"valor_devolvido"`
	Motivo         string `json:"motivo"`
}

// ehMotoristaDoEscrow informa se o endereço é motorista de pelo menos um trecho da reserva.
func ehMotoristaDoEscrow(x Escrow, endereco string) bool {
	for _, t := range x.Trechos {
		if t.Motorista == endereco {
			return true
		}
	}
	return false
}

// aplicarCancelamentoRede executa as regras de cancelamento diretamente na máquina de estados,
// usando o timestamp consensual do bloco (nunca o relógio local do servidor).
func (v *visaoEstado) aplicarCancelamentoRede(x Escrow, remetente string, timestampRef int64) error {
	ehPassageiro := x.Passageiro == remetente
	ehMotorista := ehMotoristaDoEscrow(x, remetente)
	if !ehPassageiro && !ehMotorista {
		return ErrEscrowNaoAutorizado
	}

	// Caso 1: Cancelamento por iniciativa do motorista -> devolução integral (100%) ao passageiro
	// e registro permanente da ocorrência vinculada ao motorista.
	if ehMotorista && !ehPassageiro {
		saldoPass := v.saldo(x.Passageiro)
		if math.MaxUint64-saldoPass < x.ValorTotal {
			return ErrOverflowSaldo
		}
		v.saldos[x.Passageiro] = saldoPass + x.ValorTotal
		x.Cancelado = true
		x.CanceladoPor = remetente
		x.ValorDevolvido = x.ValorTotal
		x.ValorRetido = 0
		v.escrows[x.ReservaID] = x

		v.ocorrenciasCancelamento = append(v.ocorrenciasCancelamento, OcorrenciaCancelamento{
			ReservaID:      x.ReservaID,
			Usuario:        remetente,
			Tipo:           TipoOcorrenciaCancelamentoMotorista,
			Timestamp:      timestampRef,
			ValorRetido:    0,
			ValorDevolvido: x.ValorTotal,
			Motivo:         "cancelamento de viagem por iniciativa do motorista",
		})
		return nil
	}

	// Caso 2: Cancelamento pelo passageiro.
	// Verifica se está dentro do prazo gratuito (antes de HorarioPartida - 24h) ou sem horário definido.
	tardio := x.HorarioPartida > 0 && timestampRef > (x.HorarioPartida-PrazoCancelamentoGratuitoSegundos)

	if !tardio {
		saldoPass := v.saldo(x.Passageiro)
		if math.MaxUint64-saldoPass < x.ValorTotal {
			return ErrOverflowSaldo
		}
		v.saldos[x.Passageiro] = saldoPass + x.ValorTotal
		x.Cancelado = true
		x.CanceladoPor = remetente
		x.ValorDevolvido = x.ValorTotal
		x.ValorRetido = 0
		v.escrows[x.ReservaID] = x
		return nil
	}

	// Caso 3: Cancelamento TARDIO pelo passageiro -> retém 30% proporcional a cada trecho
	// para indenizar os motoristas e devolve o restante (~70%) ao passageiro,
	// gravando automaticamente ocorrência pública de CANCELAMENTO_TARDIO.
	novosSaldosMotoristas := map[string]uint64{}
	var totalRetido uint64
	for _, t := range x.Trechos {
		retencaoTrecho := (t.Valor * PercentualRetencaoCancelamentoTardio) / 100
		if retencaoTrecho == 0 && t.Valor > 0 {
			// Garante retenção mínima de 1 token quando o trecho tem valor > 0
			retencaoTrecho = 1
		}
		s, ok := novosSaldosMotoristas[t.Motorista]
		if !ok {
			s = v.saldo(t.Motorista)
		}
		if math.MaxUint64-s < retencaoTrecho {
			return ErrOverflowSaldo
		}
		novosSaldosMotoristas[t.Motorista] = s + retencaoTrecho
		totalRetido += retencaoTrecho
	}

	if totalRetido > x.ValorTotal {
		totalRetido = x.ValorTotal
	}
	valorDevolvido := x.ValorTotal - totalRetido

	saldoPass := v.saldo(x.Passageiro)
	if math.MaxUint64-saldoPass < valorDevolvido {
		return ErrOverflowSaldo
	}

	// Aplica créditos aos motoristas e devolução ao passageiro atomicamente na visão
	for mot, novoSaldo := range novosSaldosMotoristas {
		v.saldos[mot] = novoSaldo
	}
	v.saldos[x.Passageiro] = saldoPass + valorDevolvido

	x.Cancelado = true
	x.CanceladoTardio = true
	x.CanceladoPor = remetente
	x.ValorDevolvido = valorDevolvido
	x.ValorRetido = totalRetido
	v.escrows[x.ReservaID] = x

	v.ocorrenciasCancelamento = append(v.ocorrenciasCancelamento, OcorrenciaCancelamento{
		ReservaID:      x.ReservaID,
		Usuario:        remetente,
		Tipo:           TipoOcorrenciaCancelamentoTardio,
		Timestamp:      timestampRef,
		ValorRetido:    totalRetido,
		ValorDevolvido: valorDevolvido,
		Motivo:         fmt.Sprintf("cancelamento tardio pelo passageiro (retenção de %d%%)", PercentualRetencaoCancelamentoTardio),
	})
	return nil
}

// OcorrenciasCancelamentoPorUsuario retorna todas as ocorrências de cancelamento
// registradas permanentemente para um endereço criptográfico.
func (e *Estado) OcorrenciasCancelamentoPorUsuario(endereco string) []OcorrenciaCancelamento {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []OcorrenciaCancelamento
	for _, oc := range e.ocorrenciasCancelamento {
		if oc.Usuario == endereco {
			out = append(out, oc)
		}
	}
	return out
}

// TodasOcorrenciasCancelamento retorna cópia de todas as ocorrências de cancelamento do ledger.
func (e *Estado) TodasOcorrenciasCancelamento() []OcorrenciaCancelamento {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]OcorrenciaCancelamento, len(e.ocorrenciasCancelamento))
	copy(out, e.ocorrenciasCancelamento)
	return out
}
