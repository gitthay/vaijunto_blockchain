package blockchain

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// O registro de voto é gravado antes de devolver a assinatura ao proponente.
func (n *NoConsenso) carregarVotos() error {
	dados, err := os.ReadFile(n.cadeia.caminhoArquivo + ".votos.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(dados, &n.propostasVotadas); err != nil {
		return fmt.Errorf("registro de votos inválido: %w", err)
	}
	if n.propostasVotadas == nil {
		return errors.New("registro de votos nulo")
	}
	for i, b := range n.propostasVotadas {
		if i != b.Indice {
			return errors.New("índice de voto inválido")
		}
		h, e := b.CalcularHash()
		if e != nil || h != b.Hash {
			return errors.New("hash do voto inválido")
		}
		if !n.temVotoProprio(b) {
			return errors.New("registro de voto sem assinatura do validador local")
		}
		n.votosEmitidos[i] = b.Hash
	}
	return nil
}

// Chamado com n.mu adquirido. Nunca substitui um voto por outro hash.
func (n *NoConsenso) persistirVoto(b Bloco) error {
	if n.usaRodadas(b.Indice) {
		return ErrPropostaRejeitada
	}
	if h, ok := n.votosEmitidos[b.Indice]; ok {
		if h != b.Hash {
			return ErrPropostaRejeitada
		}
		return nil
	}
	// Preserva apenas votos válidos e distintos, inclusive a assinatura local.
	votos := []VotoValidador{}
	vistos := map[string]bool{}
	for _, v := range b.Votos {
		if !vistos[v.Endereco] && n.verificarValidadorAutorizado(v.Endereco, v.ChavePublica) == nil && ValidarIdentidadeAssinada(v.Endereco, v.ChavePublica, []byte(b.Hash), v.Assinatura) == nil {
			votos = append(votos, v)
			vistos[v.Endereco] = true
		}
	}
	if !vistos[n.carteira.Endereco] {
		v, err := b.AssinarVoto(n.validadorID, n.carteira)
		if err != nil {
			return err
		}
		votos = append(votos, v)
	}
	b.Votos = votos
	n.propostasVotadas[b.Indice] = b
	dados, err := json.Marshal(n.propostasVotadas)
	if err == nil {
		err = gravarVotos(n.cadeia.caminhoArquivo+".votos.json", dados)
	}
	if err != nil {
		delete(n.propostasVotadas, b.Indice)
		return err
	}
	n.votosEmitidos[b.Indice] = b.Hash
	return nil
}
func gravarVotos(path string, dados []byte) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".vj-tmp-*")
	if e != nil {
		return e
	}
	tmpPath := f.Name()
	renomeado := false
	defer func() {
		if !renomeado {
			_ = os.Remove(tmpPath)
		}
	}()
	_, e = f.Write(dados)
	if e == nil {
		e = f.Sync()
	}
	c := f.Close()
	if e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	// Em volumes montados no Windows/OneDrive/Docker Desktop, o arquivo alvo pode estar
	// brevemente travado por antivírus/sincronização durante os.Rename; fazemos retry curto.
	pausas := []time.Duration{15, 30, 45, 60, 90, 120, 150, 200}
	for tentativa := 0; tentativa <= len(pausas); tentativa++ {
		if e = os.Rename(tmpPath, path); e == nil {
			renomeado = true
			return nil
		}
		if tentativa < len(pausas) {
			time.Sleep(pausas[tentativa] * time.Millisecond)
		}
	}
	return e
}
func mesmasTransacoes(a, b []Transacao) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}
func (n *NoConsenso) blocoDasTransacoes(txs []Transacao) (Bloco, bool) {
	for _, b := range n.cadeia.ObterBlocos() {
		if mesmasTransacoes(b.Transacoes, txs) {
			return b, true
		}
	}
	return Bloco{}, false
}

// TemQuorumDisponivel informa se há validadores saudáveis suficientes alcançáveis para formar quórum.
func (n *NoConsenso) TemQuorumDisponivel() bool {
	return n.quorumDisponivel()
}

// Pré-checagem apenas de disponibilidade; não substitui o quórum assinado.
func (n *NoConsenso) quorumDisponivel() bool {
	n.mu.Lock()
	peers := append([]string(nil), n.peers...)
	falhaLocal := n.falhaPersistenciaRodadas
	n.mu.Unlock()
	vistos := map[string]bool{}
	if !falhaLocal {
		vistos[n.carteira.Endereco] = true
	}
	quorum := n.Quorum()
	if len(vistos) >= quorum {
		return true
	}
	respostas := make(chan string, len(peers))
	for _, p := range peers {
		go func(url string) {
			r, e := n.clienteHTTP.Get(url + "/api/blockchain/identidade")
			if e != nil {
				respostas <- ""
				return
			}
			defer r.Body.Close()
			var id IdentidadeNo
			if r.StatusCode != http.StatusOK || json.NewDecoder(r.Body).Decode(&id) != nil || id.FalhaPersistencia || n.verificarValidadorAutorizado(id.Endereco, id.ChavePublica) != nil || id.AtivacaoRodadas != n.alturaAtivacaoRodadas {
				respostas <- ""
				return
			}
			respostas <- id.Endereco
		}(p)
	}
	for i := 0; i < len(peers); i++ {
		if end := <-respostas; end != "" {
			vistos[end] = true
			if len(vistos) >= quorum {
				return true
			}
		}
	}
	return len(vistos) >= quorum
}

func (n *NoConsenso) temVotoProprio(b Bloco) bool {
	for _, v := range b.Votos {
		if v.Endereco == n.carteira.Endereco && v.ChavePublica == n.carteira.ChavePublica && ValidarIdentidadeAssinada(v.Endereco, v.ChavePublica, []byte(b.Hash), v.Assinatura) == nil {
			return true
		}
	}
	return false
}

// Compartilha apenas o candidato pendente na próxima altura, com votos assinados.
func (n *NoConsenso) handlerPendente(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método inválido", 405)
		return
	}
	n.mu.Lock()
	b, ok := n.propostasVotadas[n.cadeia.UltimoBloco().Indice+1]
	n.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(b)
}

// Não desbloqueia votos conflitantes: se há mais de um hash, falha com segurança.
func (n *NoConsenso) buscarPropostaPendente(topo Bloco) (*Bloco, error) {
	n.mu.Lock()
	peers := append([]string(nil), n.peers...)
	local, ok := n.propostasVotadas[topo.Indice+1]
	n.mu.Unlock()
	grupos := map[string]Bloco{}
	if ok {
		n.agregarCandidato(grupos, local, topo)
	}
	candidatos := make(chan Bloco, len(peers))
	var wg sync.WaitGroup
	for _, p := range peers {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			r, e := n.clienteHTTP.Get(url + "/api/blockchain/pendente")
			if e != nil {
				return
			}
			defer r.Body.Close()
			var b Bloco
			if r.StatusCode != 200 || json.NewDecoder(r.Body).Decode(&b) != nil || b.ValidarEstrutura(&topo) != nil || n.verificarValidadorAutorizado(b.ProponenteEndereco, b.ProponentePubKey) != nil {
				return
			}
			candidatos <- b
		}(p)
	}
	wg.Wait()
	close(candidatos)
	for b := range candidatos {
		n.agregarCandidato(grupos, b, topo)
	}
	var melhor, certificado *Bloco
	for _, b := range grupos {
		c := b
		melhor = &c
		if n.ValidarQuorumBloco(c) == nil {
			if certificado != nil {
				return nil, ErrCadeiaAdulterada
			}
			certificado = &c
		}
	}
	if certificado != nil {
		return certificado, nil
	}
	if len(grupos) > 1 {
		return nil, fmt.Errorf("%w: propostas conflitantes sem certificado", ErrPropostaRejeitada)
	}
	return melhor, nil
}

// Une somente assinaturas válidas do mesmo hash.
func (n *NoConsenso) agregarCandidato(grupos map[string]Bloco, b Bloco, topo Bloco) {
	if b.ValidarEstrutura(&topo) != nil || n.verificarValidadorAutorizado(b.ProponenteEndereco, b.ProponentePubKey) != nil {
		return
	}
	c, ok := grupos[b.Hash]
	if !ok {
		c = b
		c.Votos = nil
	}
	vistos := map[string]bool{}
	for _, v := range c.Votos {
		vistos[v.Endereco] = true
	}
	for _, v := range b.Votos {
		if !vistos[v.Endereco] && n.verificarValidadorAutorizado(v.Endereco, v.ChavePublica) == nil && ValidarIdentidadeAssinada(v.Endereco, v.ChavePublica, []byte(b.Hash), v.Assinatura) == nil {
			c.Votos = append(c.Votos, v)
			vistos[v.Endereco] = true
		}
	}
	if len(c.Votos) > 0 {
		grupos[b.Hash] = c
	}
}

// RecuperarPendencias retoma propostas sem reenvio pelo cliente.
func (n *NoConsenso) RecuperarPendencias() error {
	if _, err := n.SincronizarComPeers(); err != nil {
		return err
	}
	if n.usaRodadas(n.cadeia.UltimoBloco().Indice + 1) {
		return n.recuperarRodadas()
	}
	b, err := n.buscarPropostaPendente(n.cadeia.UltimoBloco())
	if err != nil || b == nil {
		return err
	}
	if n.ValidarQuorumBloco(*b) == nil {
		n.muProposta.Lock()
		defer n.muProposta.Unlock()
		if err := n.ReceberBlocoConfirmado(*b); err != nil {
			return err
		}
		n.propagarBlocoConfirmado(*b)
		return nil
	}
	if err := b.ValidarTimestampProposta(time.Now()); err != nil {
		return err
	}
	_, err = n.proporLocalmente(b.Transacoes)
	return err
}
