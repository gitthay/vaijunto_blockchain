package blockchain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const rotaRodadas = "/api/blockchain/rodadas/"

func rotaRodadaPOST[T, R any](mux *http.ServeMux, caminho string, f func(T) (R, error)) {
	mux.HandleFunc(rotaRodadas+caminho, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "método inválido", 405)
			return
		}
		var p T
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&p); err != nil {
			http.Error(w, "JSON inválido", 400)
			return
		}
		v, err := f(p)
		if err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
}
func (n *NoConsenso) registrarRotasRodadas(mux *http.ServeMux) {
	rotaRodadaPOST(mux, "mudanca", n.prometerRodada)
	rotaRodadaPOST(mux, "preparo", n.prepararRodada)
	rotaRodadaPOST(mux, "confirmacao", n.confirmarRodada)
	mux.HandleFunc(rotaRodadas+"estado", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "método inválido", 405)
			return
		}
		n.mu.Lock()
		e, ok := n.estadosRodadas[n.cadeia.UltimoBloco().Indice+1]
		n.mu.Unlock()
		if !ok {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(e)
	})
}
func (n *NoConsenso) copiarPeersRodada() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.peers...)
}
func coletarRodada[T, R any](n *NoConsenso, rota string, p T, local func(T) (R, error)) []R {
	peers := n.copiarPeersRodada()
	type item struct {
		val R
		ok  bool
	}
	resultados := make(chan item, len(peers))
	var out []R
	if v, e := local(p); e == nil {
		out = append(out, v)
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return nil
	}
	for _, peer := range peers {
		go func(url string) {
			resp, e := n.clienteHTTP.Post(url+rotaRodadas+rota, "application/json", bytes.NewReader(raw))
			if e != nil {
				resultados <- item{}
				return
			}
			defer resp.Body.Close()
			var v R
			if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&v) == nil {
				resultados <- item{val: v, ok: true}
				return
			}
			resultados <- item{}
		}(peer)
	}
	quorum := n.Quorum()
	var grace <-chan time.Time
	var timer *time.Timer
	if len(out) >= quorum {
		timer = time.NewTimer(150 * time.Millisecond)
		grace = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for i := 0; i < len(peers); i++ {
		select {
		case res := <-resultados:
			if res.ok {
				out = append(out, res.val)
				if timer == nil && len(out) >= quorum {
					timer = time.NewTimer(150 * time.Millisecond)
					grace = timer.C
				}
			}
		case <-grace:
			return out
		}
	}
	return out
}
func (n *NoConsenso) consultarRodadas(topo Bloco) []estadoRodada {
	peers := n.copiarPeersRodada()
	out := make(chan estadoRodada, len(peers)+1)
	n.mu.Lock()
	e, ok := n.estadosRodadas[topo.Indice+1]
	n.mu.Unlock()
	if ok {
		out <- e
	}
	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			resp, e := n.clienteHTTP.Get(url + rotaRodadas + "estado")
			if e != nil {
				return
			}
			defer resp.Body.Close()
			var s estadoRodada
			if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&s) == nil {
				out <- s
			}
		}(peer)
	}
	wg.Wait()
	close(out)
	var estados []estadoRodada
	for s := range out {
		if n.validarMudanca(s.Mudanca, topo) == nil {
			estados = append(estados, s)
		}
	}
	return estados
}
func (n *NoConsenso) novaRodada(topo Bloco, r uint64) (pedidoRodada, error) {
	p := pedidoRodada{Altura: topo.Indice + 1, Anterior: topo.Hash, Rodada: r, Coordenador: n.carteira.Endereco, Publica: n.carteira.ChavePublica}
	sig, e := AssinarDados(n.carteira.ChavePrivada, p.bytes())
	p.Assinatura = sig
	return p, e
}
func (n *NoConsenso) executarRodada(topo Bloco, txs []Transacao, r uint64) (Bloco, error) {
	p, e := n.novaRodada(topo, r)
	if e != nil {
		return Bloco{}, e
	}
	respostas := coletarRodada(n, "mudanca", p, n.prometerRodada)
	ms := []mudancaRodada{}
	vistos := map[string]bool{}
	for _, m := range respostas {
		if m.Pedido == p && !vistos[m.Endereco] && n.validarMudanca(m, topo) == nil {
			ms = append(ms, m)
			vistos[m.Endereco] = true
		}
	}
	maior, e := n.selecionarPreparado(p, ms, topo)
	if e != nil {
		return Bloco{}, e
	}
	var b Bloco
	if maior != nil {
		b = maior.Bloco
	} else {
		b, e = NovoBloco(topo, txs, n.validadorID, n.carteira, time.Now().Unix())
		if e != nil {
			return Bloco{}, e
		}
		b.Votos = nil // a assinatura do proponente não é confirmação V2
	}
	if est := n.cadeia.Estado(); est != nil {
		if e = est.ValidarBloco(b); e != nil {
			return Bloco{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, e)
		}
	}
	proposta := propostaRodada{Pedido: p, Mudancas: ms, Bloco: b}
	proposta.Assinatura, e = AssinarDados(n.carteira.ChavePrivada, proposta.bytes())
	if e != nil {
		return Bloco{}, e
	}
	c := certificadoPreparo{Rodada: r, Bloco: b}
	vistos = map[string]bool{}
	for _, v := range coletarRodada(n, "preparo", proposta, n.prepararRodada) {
		if !vistos[v.Endereco] && n.verificarAssinaturaRodada(v.Endereco, v.Publica, bytesFase("PREPARO", b, r), v.Assinatura) == nil {
			c.Votos = append(c.Votos, v)
			vistos[v.Endereco] = true
		}
	}
	if e = n.validarPreparo(c, topo); e != nil {
		return Bloco{}, e
	}
	b.RodadaConsenso = r
	vistos = map[string]bool{}
	for _, v := range coletarRodada(n, "confirmacao", c, n.confirmarRodada) {
		if !vistos[v.Endereco] && n.verificarAssinaturaRodada(v.Endereco, v.ChavePublica, b.bytesVotoConfirmacao(), v.Assinatura) == nil {
			b.Votos = append(b.Votos, v)
			vistos[v.Endereco] = true
		}
	}
	if e = n.ValidarQuorumBloco(b); e != nil {
		return Bloco{}, e
	}
	if e = n.ReceberBlocoConfirmado(b); e != nil {
		return Bloco{}, e
	}
	n.propagarBlocoConfirmado(b)
	return b, nil
}
func (n *NoConsenso) proporRodadas(txs []Transacao) (Bloco, error) {
	n.muProposta.Lock()
	defer n.muProposta.Unlock()
	if len(txs) == 0 {
		return Bloco{}, ErrSemTransacoesParaBloco
	}
	for _, tx := range txs {
		if e := tx.ValidarAssinatura(); e != nil {
			return Bloco{}, e
		}
	}
	var ultimaFalha error = ErrQuorumNaoAtingido
	for tentativa := 0; tentativa < 3; tentativa++ {
		if _, e := n.SincronizarComPeers(); e != nil {
			return Bloco{}, e
		}
		if b, ok := n.blocoDasTransacoes(txs); ok {
			return b, n.ValidarQuorumBloco(b)
		}
		if !n.quorumDisponivel() {
			return Bloco{}, ErrQuorumNaoAtingido
		}
		topo := n.cadeia.UltimoBloco()
		if !n.usaRodadas(topo.Indice + 1) {
			return Bloco{}, ErrPropostaRejeitada
		}
		r := uint64(1)
		for _, s := range n.consultarRodadas(topo) {
			if s.Mudanca.Pedido.Rodada >= r {
				r = s.Mudanca.Pedido.Rodada + 1
			}
		}
		if r == 0 || r == ^uint64(0) {
			return Bloco{}, ErrPropostaRejeitada
		}
		b, e := n.executarRodada(topo, txs, r)
		if e == nil {
			if mesmasTransacoes(b.Transacoes, txs) {
				return b, nil
			}
			ultimaFalha = ErrPropostaRejeitada
			continue
		}
		ultimaFalha = e
		// Uma nova tentativa consulta as promessas persistidas e usa rodada superior.
	}
	return Bloco{}, ultimaFalha
}

// A preferência pelo primeiro nó acessível reduz corridas entre recuperadores.
// Qualquer nó pode coordenar se os anteriores estiverem indisponíveis.
func (n *NoConsenso) recuperadorPreferencial() bool {
	n.mu.Lock()
	propria := n.urlPropria
	n.mu.Unlock()
	if propria == "" {
		return true
	}
	for _, url := range n.listarNosOrdenados() {
		if url == propria {
			return true
		}
		resp, e := n.clienteHTTP.Get(url + "/api/blockchain/identidade")
		if e == nil {
			var id IdentidadeNo
			ok := resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&id) == nil && !id.FalhaPersistencia && n.verificarValidadorAutorizado(id.Endereco, id.ChavePublica) == nil && id.AtivacaoRodadas == n.alturaAtivacaoRodadas
			resp.Body.Close()
			if ok {
				return false
			}
		}
	}
	return true
}
func (n *NoConsenso) recuperarRodadas() error {
	if !n.recuperadorPreferencial() {
		return nil
	}
	topo := n.cadeia.UltimoBloco()
	var escolhido *Bloco
	var maior uint64
	estados := n.consultarRodadas(topo)
	for _, s := range estados {
		if c := s.Preparado; c != nil && n.validarPreparo(*c, topo) == nil {
			if escolhido == nil || c.Rodada >= maior {
				b := c.Bloco
				escolhido = &b
				maior = c.Rodada
			}
		}
	}
	if escolhido == nil {
		for _, s := range estados {
			if s.Candidato != nil && s.Voto != nil && s.Voto.Endereco == s.Mudanca.Endereco && n.validarCandidatoRodada(*s.Candidato, topo) == nil && n.verificarAssinaturaRodada(s.Voto.Endereco, s.Voto.Publica, bytesFase("PREPARO", *s.Candidato, s.RodadaVoto), s.Voto.Assinatura) == nil {
				if escolhido == nil || s.RodadaVoto > maior || (s.RodadaVoto == maior && s.Candidato.Hash < escolhido.Hash) {
					escolhido = s.Candidato
					maior = s.RodadaVoto
				}
			}
		}
	}
	if escolhido == nil {
		return nil
	}
	_, e := n.proporRodadas(escolhido.Transacoes)
	return e
}
