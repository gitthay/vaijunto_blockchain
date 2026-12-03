package blockchain

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
)

// Erros sentinela das operações de reputação e ocorrências.
var (
	ErrNotaInvalida           = errors.New("nota de avaliação deve estar entre 1 e 5")
	ErrReputacaoNaoAutorizada = errors.New("remetente não participou desta reserva com o usuário alvo")
	ErrViagemNaoConcluida     = errors.New("avaliação permitida apenas após a conclusão da viagem")
	ErrAvaliacaoDuplicada     = errors.New("avaliação já registrada por este autor para este alvo nesta reserva")
	ErrAusenciaJaRegistrada   = errors.New("ausência já registrada por este autor para este usuário nesta reserva")
	ErrDenunciaDuplicada      = errors.New("denúncia já registrada por este autor contra este usuário nesta reserva")
	ErrMotivoObrigatorio      = errors.New("motivo da denúncia é obrigatório")
)

// Payloads assináveis das transações de reputação.
type PayloadAvaliar struct {
	ReservaID  string `json:"reserva_id"`
	Alvo       string `json:"alvo"`
	Nota       uint8  `json:"nota"`
	Comentario string `json:"comentario,omitempty"`
}

type PayloadRegistrarAusencia struct {
	ReservaID string `json:"reserva_id"`
	Ausente   string `json:"ausente"`
	Motivo    string `json:"motivo,omitempty"`
}

type PayloadDenunciar struct {
	ReservaID string `json:"reserva_id"`
	Acusado   string `json:"acusado"`
	Motivo    string `json:"motivo"`
}

// Registros públicos e imutáveis (append-only) vinculados ao endereço VJ-... do usuário.
// Não existem operações de edição, ocultação ou exclusão no ledger.
type RegistroAvaliacao struct {
	TransacaoID string `json:"transacao_id"`
	ReservaID   string `json:"reserva_id"`
	Autor       string `json:"autor"`
	Alvo        string `json:"alvo"`
	Nota        uint8  `json:"nota"`
	Comentario  string `json:"comentario,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

type RegistroAusencia struct {
	TransacaoID string `json:"transacao_id"`
	ReservaID   string `json:"reserva_id"`
	Autor       string `json:"autor"`
	Ausente     string `json:"ausente"`
	Motivo      string `json:"motivo,omitempty"`
	Timestamp   int64  `json:"timestamp"`
}

type RegistroDenuncia struct {
	TransacaoID string `json:"transacao_id"`
	ReservaID   string `json:"reserva_id"`
	Autor       string `json:"autor"`
	Acusado     string `json:"acusado"`
	Motivo      string `json:"motivo"`
	Timestamp   int64  `json:"timestamp"`
}

// ResumoReputacao consolida todo o histórico público de conduta de um usuário (VJ-...),
// independente da empresa em que ele se cadastrou ou para qual migrou.
type ResumoReputacao struct {
	Usuario                     string                   `json:"usuario"`
	MediaNotas                  float64                  `json:"media_notas"`
	TotalAvaliacoes             int                      `json:"total_avaliacoes"`
	TotalAusencias              int                      `json:"total_ausencias"`
	TotalDenuncias              int                      `json:"total_denuncias"`
	TotalCancelamentosTardios   int                      `json:"total_cancelamentos_tardios"`
	TotalCancelamentosMotorista int                      `json:"total_cancelamentos_motorista"`
	Avaliacoes                  []RegistroAvaliacao      `json:"avaliacoes,omitempty"`
	Ausencias                   []RegistroAusencia       `json:"ausencias,omitempty"`
	Denuncias                   []RegistroDenuncia       `json:"denuncias,omitempty"`
	Cancelamentos               []OcorrenciaCancelamento `json:"cancelamentos,omitempty"`
}

// participacaoValidaNaReserva garante que autor e alvo realmente participaram juntos da reserva
// em papéis complementares (passageiro <-> motorista de algum trecho), impedindo autoavaliação
// e falsificação por quem não viajou.
func participacaoValidaNaReserva(x Escrow, autor, alvo string) bool {
	if autor == "" || alvo == "" || autor == alvo {
		return false
	}
	if autor == x.Passageiro && ehMotoristaDoEscrow(x, alvo) {
		return true
	}
	if ehMotoristaDoEscrow(x, autor) && alvo == x.Passageiro {
		return true
	}
	return false
}

func (v *visaoEstado) jaAvaliou(reservaID, autor, alvo string) bool {
	for _, a := range v.base.avaliacoes {
		if a.ReservaID == reservaID && a.Autor == autor && a.Alvo == alvo {
			return true
		}
	}
	for _, a := range v.avaliacoes {
		if a.ReservaID == reservaID && a.Autor == autor && a.Alvo == alvo {
			return true
		}
	}
	return false
}

func (v *visaoEstado) jaRegistrouAusencia(reservaID, autor, ausente string) bool {
	for _, a := range v.base.ausencias {
		if a.ReservaID == reservaID && a.Autor == autor && a.Ausente == ausente {
			return true
		}
	}
	for _, a := range v.ausencias {
		if a.ReservaID == reservaID && a.Autor == autor && a.Ausente == ausente {
			return true
		}
	}
	return false
}

func (v *visaoEstado) jaDenunciou(reservaID, autor, acusado string) bool {
	for _, d := range v.base.denuncias {
		if d.ReservaID == reservaID && d.Autor == autor && d.Acusado == acusado {
			return true
		}
	}
	for _, d := range v.denuncias {
		if d.ReservaID == reservaID && d.Autor == autor && d.Acusado == acusado {
			return true
		}
	}
	return false
}

func (v *visaoEstado) aplicarReputacao(tx Transacao) error {
	tsRef := v.timestampBloco
	if tsRef == 0 {
		tsRef = tx.Timestamp
	}

	switch tx.Tipo {
	case TxAvaliar:
		var p PayloadAvaliar
		if err := decodificarPayload(tx.Payload, &p); err != nil {
			return err
		}
		if !idValido(p.ReservaID) || len(p.Comentario) > 500 {
			return ErrPayloadInvalido
		}
		if err := validarFormatoEndereco(p.Alvo); err != nil {
			return ErrPayloadInvalido
		}
		if p.Nota < 1 || p.Nota > 5 {
			return ErrNotaInvalida
		}
		x, ok := v.escrow(p.ReservaID)
		if !ok {
			return ErrEscrowInexistente
		}
		if !x.Concluido {
			return ErrViagemNaoConcluida
		}
		if !participacaoValidaNaReserva(x, tx.Remetente, p.Alvo) {
			return ErrReputacaoNaoAutorizada
		}
		if v.jaAvaliou(p.ReservaID, tx.Remetente, p.Alvo) {
			return ErrAvaliacaoDuplicada
		}
		v.avaliacoes = append(v.avaliacoes, RegistroAvaliacao{
			TransacaoID: tx.ID,
			ReservaID:   p.ReservaID,
			Autor:       tx.Remetente,
			Alvo:        p.Alvo,
			Nota:        p.Nota,
			Comentario:  strings.TrimSpace(p.Comentario),
			Timestamp:   tsRef,
		})

	case TxRegistrarAusencia:
		var p PayloadRegistrarAusencia
		if err := decodificarPayload(tx.Payload, &p); err != nil {
			return err
		}
		if !idValido(p.ReservaID) || len(p.Motivo) > 500 {
			return ErrPayloadInvalido
		}
		if err := validarFormatoEndereco(p.Ausente); err != nil {
			return ErrPayloadInvalido
		}
		x, ok := v.escrow(p.ReservaID)
		if !ok {
			return ErrEscrowInexistente
		}
		if x.Cancelado {
			return ErrEscrowCancelado
		}
		if !participacaoValidaNaReserva(x, tx.Remetente, p.Ausente) {
			return ErrReputacaoNaoAutorizada
		}
		if v.jaRegistrouAusencia(p.ReservaID, tx.Remetente, p.Ausente) {
			return ErrAusenciaJaRegistrada
		}
		v.ausencias = append(v.ausencias, RegistroAusencia{
			TransacaoID: tx.ID,
			ReservaID:   p.ReservaID,
			Autor:       tx.Remetente,
			Ausente:     p.Ausente,
			Motivo:      strings.TrimSpace(p.Motivo),
			Timestamp:   tsRef,
		})

	case TxDenunciar:
		var p PayloadDenunciar
		if err := decodificarPayload(tx.Payload, &p); err != nil {
			return err
		}
		if !idValido(p.ReservaID) || len(p.Motivo) > 500 {
			return ErrPayloadInvalido
		}
		if strings.TrimSpace(p.Motivo) == "" {
			return ErrMotivoObrigatorio
		}
		if err := validarFormatoEndereco(p.Acusado); err != nil {
			return ErrPayloadInvalido
		}
		x, ok := v.escrow(p.ReservaID)
		if !ok {
			return ErrEscrowInexistente
		}
		if !participacaoValidaNaReserva(x, tx.Remetente, p.Acusado) {
			return ErrReputacaoNaoAutorizada
		}
		if v.jaDenunciou(p.ReservaID, tx.Remetente, p.Acusado) {
			return ErrDenunciaDuplicada
		}
		v.denuncias = append(v.denuncias, RegistroDenuncia{
			TransacaoID: tx.ID,
			ReservaID:   p.ReservaID,
			Autor:       tx.Remetente,
			Acusado:     p.Acusado,
			Motivo:      strings.TrimSpace(p.Motivo),
			Timestamp:   tsRef,
		})
	}
	return nil
}

// Reputacao retorna o histórico público completo e a média de avaliações de um usuário (VJ-...).
func (e *Estado) Reputacao(endereco string) ResumoReputacao {
	e.mu.RLock()
	defer e.mu.RUnlock()

	res := ResumoReputacao{Usuario: endereco}
	var somaNotas uint64
	for _, a := range e.avaliacoes {
		if a.Alvo == endereco {
			res.Avaliacoes = append(res.Avaliacoes, a)
			somaNotas += uint64(a.Nota)
		}
	}
	res.TotalAvaliacoes = len(res.Avaliacoes)
	if res.TotalAvaliacoes > 0 {
		res.MediaNotas = math.Round((float64(somaNotas)/float64(res.TotalAvaliacoes))*100) / 100
	}

	for _, a := range e.ausencias {
		if a.Ausente == endereco {
			res.Ausencias = append(res.Ausencias, a)
		}
	}
	res.TotalAusencias = len(res.Ausencias)

	for _, d := range e.denuncias {
		if d.Acusado == endereco {
			res.Denuncias = append(res.Denuncias, d)
		}
	}
	res.TotalDenuncias = len(res.Denuncias)

	for _, c := range e.ocorrenciasCancelamento {
		if c.Usuario == endereco {
			res.Cancelamentos = append(res.Cancelamentos, c)
			switch c.Tipo {
			case TipoOcorrenciaCancelamentoTardio:
				res.TotalCancelamentosTardios++
			case TipoOcorrenciaCancelamentoMotorista:
				res.TotalCancelamentosMotorista++
			}
		}
	}

	return res
}

// Construtores de transações de reputação assinadas pelo remetente.
func NovaTransacaoAvaliar(c *Carteira, p PayloadAvaliar, nonce uint64, timestamp int64) (Transacao, error) {
	return novaTransacaoReputacao(TxAvaliar, c, p, nonce, timestamp)
}

func NovaTransacaoRegistrarAusencia(c *Carteira, p PayloadRegistrarAusencia, nonce uint64, timestamp int64) (Transacao, error) {
	return novaTransacaoReputacao(TxRegistrarAusencia, c, p, nonce, timestamp)
}

func NovaTransacaoDenunciar(c *Carteira, p PayloadDenunciar, nonce uint64, timestamp int64) (Transacao, error) {
	return novaTransacaoReputacao(TxDenunciar, c, p, nonce, timestamp)
}

func novaTransacaoReputacao(tipo TipoTransacao, c *Carteira, p any, nonce uint64, timestamp int64) (Transacao, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return Transacao{}, err
	}
	tx := Transacao{Tipo: tipo, Nonce: nonce, Timestamp: timestamp, Payload: raw}
	if err = tx.Assinar(c); err != nil {
		return Transacao{}, err
	}
	return tx, nil
}
