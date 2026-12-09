package utils

// Protocolo de reserva com tokens: uma decisão financeira confirmada nunca é
// revertida por timeout do 2PC. O coordenador registra a intenção antes do envio
// ao ledger e repete a mesma transação assinada durante a recuperação.
import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"vaiJunto/blockchain"
)

func reservaComEscrow(id string) bool {
	if len(id) != 36 || !strings.HasPrefix(id, "RES-") {
		return false
	}
	_, err := hex.DecodeString(id[4:])
	return err == nil
}

type operacaoReserva struct {
	Reserva    Reserva              `json:"reserva"`
	Tx         blockchain.Transacao `json:"transacao"`
	Servidores []string             `json:"servidores"`
	Fase       string               `json:"fase"`
}

func caminhoOperacao(id string) string {
	return filepath.Join(filepath.Dir(ArquivoReservas), "operacoes_escrow", id+".json")
}
func caminhoParticipante(id string) string {
	return filepath.Join(filepath.Dir(ArquivoReservas), "participantes_escrow", id+".json")
}

// Gravação atômica de um arquivo, incluindo sincronização do arquivo e diretório.
func gravarJSONDuravel(path string, v interface{}) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".vj-*")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	renomeado := false
	defer func() {
		if !renomeado {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	e := f.Close()
	if err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	pausas := []time.Duration{15, 30, 45, 60, 90, 120, 150, 200}
	for tentativa := 0; tentativa <= len(pausas); tentativa++ {
		if err = os.Rename(tmpPath, path); err == nil {
			renomeado = true
			break
		}
		if tentativa < len(pausas) {
			time.Sleep(pausas[tentativa] * time.Millisecond)
		}
	}
	if err != nil {
		return err
	}
	return sincronizarDiretorio(filepath.Dir(path))
}
func lerJSONDuravel(path string, v interface{}) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// O redo contém as imagens posteriores da alteração de assentos e do registro
// do participante. É aplicado no boot antes de aceitar novas operações.
type redoEscrow struct {
	Caronas      []Carona     `json:"caronas"`
	Participante Transacao2PC `json:"participante"`
}

func caminhoRedo() string { return filepath.Join(filepath.Dir(ArquivoCaronas), "redo_escrow.json") }
func aplicarRedoEscrow(r redoEscrow) error {
	if err := gravarJSONDuravel(ArquivoCaronas, r.Caronas); err != nil {
		return err
	}
	if err := gravarJSONDuravel(caminhoParticipante(r.Participante.ReservaID), r.Participante); err != nil {
		return err
	}
	if err := os.Remove(caminhoRedo()); err != nil {
		return err
	}
	return sincronizarDiretorio(filepath.Dir(caminhoRedo()))
}
func recuperarRedoEscrow() error {
	var r redoEscrow
	err := lerJSONDuravel(caminhoRedo(), &r)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return aplicarRedoEscrow(r)
}
func salvarAssentosEscrow(cs []Carona, tx Transacao2PC) error {
	r := redoEscrow{cs, tx}
	if err := gravarJSONDuravel(caminhoRedo(), r); err != nil {
		return err
	}
	return aplicarRedoEscrow(r)
}

// Somente para reservas financeiras. Não permite preempção depois do voto SIM.
// A indisponibilidade do coordenador mantém o assento preparado.
func prepararEscrowLocal(req Requisicao2PCPrepare) (bool, string) {
	mu.Lock()
	defer mu.Unlock()
	if err := recuperarRedoEscrow(); err != nil {
		return false, err.Error()
	}
	var tx Transacao2PC
	err := lerJSONDuravel(caminhoParticipante(req.ReservaID), &tx)
	if err == nil {
		if tx.TransacaoID == req.TransacaoID && tx.Estado != EstadoAborted && reflect.DeepEqual(tx.TrechosLocais, req.TrechosLocais) && mesmoPlanoEscrow(tx.PlanoEscrow, req.PlanoEscrow) && reflect.DeepEqual(tx.TxEscrow, req.TxEscrow) {
			return true, "Já preparado"
		}
		return false, "Reserva já utilizada ou abortada"
	}
	if !os.IsNotExist(err) {
		return false, err.Error()
	}
	{
		if req.PlanoEscrow == nil || req.TxEscrow == nil || req.PlanoEscrow.ID != req.ReservaID || req.PlanoEscrow.PassageiroID != req.PassageiroID || req.PlanoEscrow.CoordenadorURL != req.CoordenadorURL || req.TxEscrow.ID == "" || req.TxEscrow.Remetente == "" || req.TxEscrow.Nonce == 0 || req.PlanoEscrow.ValorTotal <= 0 {
			return false, "Plano financeiro inválido"
		}
		var refs []ReferenciaTrechoLocal
		for _, tr := range req.PlanoEscrow.Itinerario {
			if tr.ServidorURL == ServidorAtualURL || tr.ServidorURL == "" && req.CoordenadorURL == ServidorAtualURL {
				refs = append(refs, ReferenciaTrechoLocal{tr.CaronaID, tr.Origem, tr.Destino})
			}
		}
		if !reflect.DeepEqual(refs, req.TrechosLocais) && !(len(refs) == 0 && len(req.TrechosLocais) == 0) {
			return false, "Trechos divergentes"
		}
	}
	cs, err := CarregarCaronas()
	if err != nil {
		return false, err.Error()
	}
	for _, tr := range req.TrechosLocais {
		achou := false
		for i := range cs {
			c := &cs[i]
			if c.ID != tr.CaronaID || !c.Ativa {
				continue
			}
			indices := localizarIndicesTrecho(*c, tr.Origem, tr.Destino)
			if len(indices) == 0 {
				break
			}
			for _, j := range indices {
				if c.Trechos[j].AssentosLivre <= 0 {
					return false, "Assentos indisponíveis"
				}
				c.Trechos[j].AssentosLivre--
			}
			achou = true
			break
		}
		if !achou {
			return false, "Trecho indisponível"
		}
	}
	tx = Transacao2PC{PlanoEscrow: req.PlanoEscrow, TxEscrow: req.TxEscrow, TransacaoID: req.TransacaoID, ReservaID: req.ReservaID, PassageiroID: req.PassageiroID, EmpresaOrigemID: req.EmpresaOrigemID, CoordenadorURL: req.CoordenadorURL, TimestampLamport: req.TimestampLamport, Estado: EstadoPrepared, TrechosLocais: req.TrechosLocais, CriadoEm: time.Now()}
	if err = salvarAssentosEscrow(cs, tx); err != nil {
		return false, err.Error()
	}
	return true, "PREPARED persistido"
}

func confirmarEscrowLocal(id string, res Reserva) (bool, string) {
	mu.Lock()
	defer mu.Unlock()
	if err := recuperarRedoEscrow(); err != nil {
		return false, err.Error()
	}
	var tx Transacao2PC
	if err := lerJSONDuravel(caminhoParticipante(id), &tx); err != nil {
		return false, err.Error()
	}
	if tx.Estado == EstadoAborted {
		return false, "Reserva abortada"
	}
	if CadeiaLocal == nil {
		return false, "Ledger indisponível"
	}
	x, ok := CadeiaLocal.Estado().Escrow(id)
	if !ok || x.Cancelado {
		return false, "Escrow não confirmado ou cancelado"
	}
	if tx.TxEscrow != nil {
		if !referenciaEscrowConfirmada(id, tx.TxEscrow) || x.Passageiro != tx.TxEscrow.Remetente || tx.PlanoEscrow == nil || float64(x.ValorTotal) != tx.PlanoEscrow.ValorTotal {
			return false, "Transação financeira original não confirmada"
		}
		res = *tx.PlanoEscrow
	}
	if tx.Estado == EstadoCommitted {
		// Regrava a imagem durável se a reserva local desapareceu.
		if tx.PlanoEscrow != nil {
			rs, err := CarregarReservas()
			if err != nil {
				return false, err.Error()
			}
			for _, r := range rs {
				if r.ID == id {
					return true, "Já confirmado"
				}
			}
			if err := SalvarOuAtualizarReservaLocalSemLock(res); err != nil {
				return false, err.Error()
			}
		}
		return true, "Já confirmado"
	}
	if res.ID != id || res.PassageiroID != tx.PassageiroID || res.CoordenadorURL != tx.CoordenadorURL {
		return false, "Reserva divergente"
	}
	if err := SalvarOuAtualizarReservaLocalSemLock(res); err != nil {
		return false, err.Error()
	}
	tx.Estado = EstadoCommitted
	if err := gravarJSONDuravel(caminhoParticipante(id), tx); err != nil {
		return false, err.Error()
	}
	return true, "COMMITTED persistido"
}

// ABORT só é enviado pelo coordenador após decisão durável anterior ao envio
// financeiro. Para cancelamentos posteriores, exige o escrow cancelado no ledger.
func abortarEscrowLocal(id string, cancelamento bool) (bool, string) {
	mu.Lock()
	defer mu.Unlock()
	return abortarEscrowSemLock(id, cancelamento)
}
func abortarEscrowSemLock(id string, cancelamento bool) (bool, string) {
	if err := recuperarRedoEscrow(); err != nil {
		return false, err.Error()
	}
	var tx Transacao2PC
	err := lerJSONDuravel(caminhoParticipante(id), &tx)
	if os.IsNotExist(err) {
		if cancelamento {
			return false, "Participante antigo"
		}
		tx = Transacao2PC{ReservaID: id, TransacaoID: id, Estado: EstadoAborted}
		if err = gravarJSONDuravel(caminhoParticipante(id), tx); err != nil {
			return false, err.Error()
		}
		return true, "ABORT registrado"
	}
	if err != nil {
		return false, err.Error()
	}
	if CadeiaLocal != nil {
		if x, ok := CadeiaLocal.Estado().Escrow(id); ok && (!cancelamento || !x.Cancelado) {
			return false, "Escrow existente: não liberar"
		}
	}
	if cancelamento {
		if CadeiaLocal == nil {
			return false, "Ledger indisponível"
		}
		x, ok := CadeiaLocal.Estado().Escrow(id)
		if !ok || !x.Cancelado {
			return false, "Cancelamento ainda não confirmado"
		}
	}
	if tx.Estado == EstadoCommitted && !cancelamento {
		return false, "COMMIT definitivo"
	}
	if tx.Estado != EstadoAborted {
		cs, err := CarregarCaronas()
		if err != nil {
			return false, err.Error()
		}
		devolverAssentosDeTransacaoEmMemoria(&cs, tx)
		tx.Estado = EstadoAborted
		if err = salvarAssentosEscrow(cs, tx); err != nil {
			return false, err.Error()
		}
	}
	if cancelamento {
		rs, err := CarregarReservas()
		if err != nil {
			return false, err.Error()
		}
		novas := make([]Reserva, 0, len(rs))
		for _, r := range rs {
			if r.ID != id {
				novas = append(novas, r)
			}
		}
		if err = gravarJSONDuravel(ArquivoReservas, novas); err != nil {
			return false, err.Error()
		}
	}
	return true, "ABORT persistido"
}

func coordenarEscrow(email string, it Itinerario, id string, tx blockchain.Transacao) (*Reserva, error) {
	muCoordenador2PC.Lock()
	defer muCoordenador2PC.Unlock()
	var op operacaoReserva
	err := lerJSONDuravel(caminhoOperacao(id), &op)
	if err == nil {
		if op.Tx.ID != tx.ID || op.Reserva.PassageiroID != email {
			return nil, fmt.Errorf("reserva já utilizada")
		}
		return avancarOperacaoEscrow(&op)
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	grupos := map[string][]ReferenciaTrechoLocal{ServidorAtualURL: nil}
	for _, t := range it.Trechos {
		srv := t.ServidorURL
		if srv == "" {
			srv = ServidorAtualURL
		}
		grupos[srv] = append(grupos[srv], ReferenciaTrechoLocal{t.CaronaID, t.Origem, t.Destino})
	}
	op = operacaoReserva{Reserva: Reserva{ID: id, PassageiroID: email, CoordenadorURL: ServidorAtualURL, Itinerario: it.Trechos, ValorTotal: it.PrecoTotal, DataCriacao: time.Now()}, Tx: tx, Fase: "PREPARANDO"}
	for srv := range grupos {
		op.Servidores = append(op.Servidores, srv)
	}
	// Ordem determinística para reduzir conflitos.
	sort.Strings(op.Servidores)
	if err = gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
		return nil, err
	}
	lamport := IncrementarLamport()
	for _, srv := range op.Servidores {
		req := Requisicao2PCPrepare{PlanoEscrow: &op.Reserva, TxEscrow: &ReferenciaEscrow{ID: op.Tx.ID, Remetente: op.Tx.Remetente, Nonce: op.Tx.Nonce}, TransacaoID: id, ReservaID: id, PassageiroID: email, EmpresaOrigemID: EmpresaAtualID, CoordenadorURL: ServidorAtualURL, TimestampLamport: lamport, TrechosLocais: grupos[srv]}
		var ok bool
		var msg string
		if srv == ServidorAtualURL {
			ok, msg = prepararEscrowLocal(req)
		} else {
			ok, msg = enviarPrepareRemoto(srv, req)
		}
		if !ok {
			op.Fase = "ABORT"
			if err = gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
				return nil, err
			}
			abortarParticipantes(op.Servidores, id, id)
			return nil, fmt.Errorf("reserva abortada: %s", msg)
		}
	}
	op.Fase = "FINANCEIRO"
	if err = gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
		return nil, err
	}
	return avancarOperacaoEscrow(&op)
}

func avancarOperacaoEscrow(op *operacaoReserva) (*Reserva, error) {
	id := op.Reserva.ID
	if op.Fase == "PREPARANDO" {
		op.Fase = "ABORT"
		if err := gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
			return nil, err
		}
	}
	if op.Fase == "ABORT" {
		abortarParticipantes(op.Servidores, id, id)
		return nil, fmt.Errorf("reserva %s abortada", id)
	}
	if op.Fase == "FINALIZADA" {
		if x, ok := CadeiaLocal.Estado().Escrow(id); ok && x.Cancelado {
			return nil, fmt.Errorf("reserva %s cancelada", id)
		}
		return &op.Reserva, nil
	}
	if op.Fase == "FINANCEIRO" {
		muCadeia.Lock()
		err := sincronizarLedger()
		sincronizado := err == nil
		if err == nil {
			if _, ok := CadeiaLocal.Estado().Escrow(id); !ok {
				_, err = submeterTransacaoLocked(op.Tx)
			}
		}
		x, ok := CadeiaLocal.Estado().Escrow(id)
		confirmada := false
		for _, b := range CadeiaLocal.ObterBlocos() {
			for _, t := range b.Transacoes {
				if t.ID == op.Tx.ID {
					confirmada = true
				}
			}
		}
		nonceConsumido := CadeiaLocal.Estado().NonceAtual(op.Tx.Remetente) >= op.Tx.Nonce
		muCadeia.Unlock()
		if sincronizado && !ok && nonceConsumido && !confirmada {
			op.Fase = "ABORT"
			if err := gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
				return nil, err
			}
			abortarParticipantes(op.Servidores, id, id)
			return nil, fmt.Errorf("reserva %s abortada: nonce consumido por outra transação confirmada", id)
		}
		if !ok || !confirmada || x.Passageiro != op.Tx.Remetente {
			return nil, fmt.Errorf("reserva %s pendente de decisão financeira: %v", id, err)
		}
		op.Fase = "COMMIT"
		if err = gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
			return nil, err
		}
	}
	if op.Fase != "COMMIT" {
		return nil, fmt.Errorf("fase inválida")
	}
	if x, ok := CadeiaLocal.Estado().Escrow(id); ok && x.Cancelado {
		for _, srv := range op.Servidores {
			if srv == ServidorAtualURL {
				abortarEscrowLocal(id, true)
			} else {
				EnviarLiberacaoRemota(srv, id, nil)
			}
		}
		return nil, fmt.Errorf("reserva %s cancelada no ledger", id)
	}
	for _, srv := range op.Servidores {
		var ok bool
		var msg string
		if srv == ServidorAtualURL {
			ok, msg = confirmarEscrowLocal(id, op.Reserva)
		} else {
			ok, msg = enviarCommitRemoto(srv, id, op.Reserva)
		}
		if !ok {
			return nil, fmt.Errorf("reserva %s com confirmação pendente: %s", id, msg)
		}
	}
	op.Fase = "FINALIZADA"
	if err := gravarJSONDuravel(caminhoOperacao(id), op); err != nil {
		return nil, err
	}
	return &op.Reserva, nil
}

func recuperarOperacoesEscrow() {
	if CadeiaLocal == nil {
		return
	}
	paths, _ := filepath.Glob(filepath.Join(filepath.Dir(ArquivoReservas), "operacoes_escrow", "*.json"))
	participantes, _ := filepath.Glob(filepath.Join(filepath.Dir(ArquivoReservas), "participantes_escrow", "*.json"))
	if len(paths) == 0 && len(participantes) == 0 {
		return
	}
	// Sincroniza o ledger fora do lock do coordenador 2PC para não bloquear reservas/conclusões.
	syncOK := sincronizarLedger() == nil
	if !muCoordenador2PC.TryLock() {
		return
	}
	defer muCoordenador2PC.Unlock()
	for _, p := range paths {
		var op operacaoReserva
		if lerJSONDuravel(p, &op) == nil && op.Fase != "FINALIZADA" {
			_, _ = avancarOperacaoEscrow(&op)
		}
	}
	// Participantes recuperam decisões financeiras mesmo sem o coordenador.
	if !syncOK {
		return
	}
	reconciliarParticipantesEscrow()
}

func mesmoPlanoEscrow(a, b *Reserva) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	return err == nil && bytes.Equal(x, y)
}

// Confere a referência com a transação registrada no ledger, não com o COMMIT HTTP.
func referenciaEscrowConfirmada(reservaID string, ref *ReferenciaEscrow) bool {
	if ref == nil {
		return false
	}
	for _, b := range CadeiaLocal.ObterBlocos() {
		for _, t := range b.Transacoes {
			if t.ID != ref.ID || t.Tipo != blockchain.TxCriarEscrow || t.Remetente != ref.Remetente || t.Nonce != ref.Nonce {
				continue
			}
			var payload blockchain.PayloadCriarEscrow
			return json.Unmarshal(t.Payload, &payload) == nil && payload.ReservaID == reservaID
		}
	}
	return false
}

func transacaoEscrowConfirmada(id string) bool {
	for _, b := range CadeiaLocal.ObterBlocos() {
		for _, t := range b.Transacoes {
			if t.ID == id && t.Tipo == blockchain.TxCriarEscrow {
				return true
			}
		}
	}
	return false
}

func reconciliarParticipantesEscrow() {
	if CadeiaLocal == nil {
		return
	}
	// Também trata cancelamento de participante que ainda não recebeu COMMIT.
	participantes, _ := filepath.Glob(filepath.Join(filepath.Dir(ArquivoReservas), "participantes_escrow", "*.json"))
	for _, p := range participantes {
		var tx Transacao2PC
		if lerJSONDuravel(p, &tx) == nil {
			if x, ok := CadeiaLocal.Estado().Escrow(tx.ReservaID); ok && x.Cancelado {
				abortarEscrowLocal(tx.ReservaID, true)
			} else if ok && (tx.Estado == EstadoPrepared || tx.Estado == EstadoCommitted) && tx.PlanoEscrow != nil && tx.TxEscrow != nil {
				confirmarEscrowLocal(tx.ReservaID, *tx.PlanoEscrow)
			} else if !ok && tx.Estado == EstadoPrepared && tx.TxEscrow != nil && CadeiaLocal.Estado().NonceAtual(tx.TxEscrow.Remetente) >= tx.TxEscrow.Nonce && !transacaoEscrowConfirmada(tx.TxEscrow.ID) {
				abortarEscrowLocal(tx.ReservaID, false)
			}
		}
	}
}

// Uma carona com reserva financeira não pode ser desativada antes da decisão
// de cancelamento assinada. A interface deve cancelar cada escrow primeiro.
// Chamado com mu adquirido.
func verificarCancelamentoCaronaEscrow(caronaID string, rs []Reserva) error {
	for _, r := range rs {
		if !reservaComEscrow(r.ID) {
			continue
		}
		if CadeiaLocal != nil {
			if x, ok := CadeiaLocal.Estado().Escrow(r.ID); ok && (x.Concluido || x.Cancelado) {
				continue
			}
		}
		for _, tr := range r.Itinerario {
			if tr.CaronaID == caronaID && (tr.ServidorURL == "" || tr.ServidorURL == ServidorAtualURL) {
				return fmt.Errorf("cancele o escrow da reserva %s antes de cancelar a carona", r.ID)
			}
		}
	}
	paths, _ := filepath.Glob(filepath.Join(filepath.Dir(ArquivoReservas), "participantes_escrow", "*.json"))
	for _, p := range paths {
		var tx Transacao2PC
		if err := lerJSONDuravel(p, &tx); err != nil {
			return err
		}
		if tx.Estado == EstadoPrepared {
			for _, tr := range tx.TrechosLocais {
				if tr.CaronaID == caronaID {
					return fmt.Errorf("carona com reserva financeira em preparação")
				}
			}
		}
	}
	return nil
}
