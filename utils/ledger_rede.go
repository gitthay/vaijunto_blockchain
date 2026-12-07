package utils

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"vaiJunto/blockchain"
)

var redeFinanceira *blockchain.RedeLedger

func iniciarLedgerDistribuido(mux *http.ServeMux) error {
	muPeers.RLock()
	peers := make([]string, 0, len(PeersConsorcio))
	for p := range PeersConsorcio {
		peers = append(peers, p)
	}
	muPeers.RUnlock()
	if len(peers) == 0 {
		return nil
	}

	// Rotas auxiliares de validação de conclusão e descoberta de endereço entre empresas
	mux.HandleFunc("/api/ledger/validar-conclusao", handlerValidarConclusao)
	mux.HandleFunc("/api/ledger/endereco", func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodGet {
			http.Error(w, "método inválido", 405)
			return
		}
		email := strings.TrimSpace(q.URL.Query().Get("email"))
		end, err := enderecoDoUsuario(email)
		if err != nil {
			http.NotFound(w, q)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(RespostaEndereco{Email: email, Endereco: end})
	})
	mux.HandleFunc("/api/ledger/usuarios", func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodGet {
			http.Error(w, "método inválido", 405)
			return
		}
		mu.Lock()
		usuarios, err := carregarUsuariosProtegidos()
		mu.Unlock()
		if err != nil {
			http.Error(w, "erro ao listar usuários", 500)
			return
		}
		lista := make([]RespostaEndereco, 0, len(usuarios))
		for _, u := range usuarios {
			if strings.TrimSpace(u.Endereco) != "" {
				lista = append(lista, RespostaEndereco{Email: u.Email, Endereco: u.Endereco})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(lista)
	})

	// Quando o Consenso BFT (NoConsensoLocal) está ativo, o consórcio opera 100% descentralizado
	// (qualquer uma das 4 empresas propõe e confirma blocos com quórum 3/4, sem líder fixo).
	if NoConsensoLocal != nil {
		return nil
	}

	lider := os.Getenv("VJ_LEDGER_LIDER_ID")
	if lider == "" {
		lider = "empresaA"
	}
	publica := os.Getenv("VJ_LEDGER_LIDER_PUBLICA")
	endereco := strings.TrimRight(os.Getenv("VJ_LEDGER_LIDER_URL"), "/")
	if publica == "" || endereco == "" {
		return fmt.Errorf("configure VJ_LEDGER_LIDER_PUBLICA, VJ_LEDGER_LIDER_URL e VJ_EMISSORES em todos os servidores")
	}
	r := &blockchain.RedeLedger{Cadeia: CadeiaLocal, ID: EmpresaAtualID, LiderID: lider, LiderURL: endereco, LiderPublica: publica, Carteira: CarteiraValidador, Peers: peers, AutorizarTransacao: autorizarConclusaoDistribuida}
	h, err := r.Handler()
	if err != nil {
		return err
	}
	redeFinanceira = r
	mux.Handle("/ledger/", h)
	go func() {
		for {
			_ = r.Sincronizar()
			time.Sleep(2 * time.Second)
		}
	}()
	return nil
}
func sincronizarLedger() error {
	if NoConsensoLocal != nil {
		_, err := NoConsensoLocal.SincronizarComPeers()
		return err
	}
	if redeFinanceira == nil {
		return nil
	}
	if err := redeFinanceira.Sincronizar(); err != nil {
		return fmt.Errorf("ledger indisponível: %w", err)
	}
	return nil
}
func submeterDistribuido(tx blockchain.Transacao) (blockchain.Bloco, error) {
	if NoConsensoLocal != nil {
		_, _ = NoConsensoLocal.SincronizarComPeers()
		return NoConsensoLocal.ProporEConfirmarBloco([]blockchain.Transacao{tx})
	}
	r, err := redeFinanceira.Enviar(tx)
	if err != nil {
		return blockchain.Bloco{}, err
	}
	if err = sincronizarLedger(); err != nil {
		return blockchain.Bloco{}, fmt.Errorf("transação gravada no coordenador; sincronização pendente: %w", err)
	}
	if !r.Confirmada {
		return blockchain.Bloco{}, fmt.Errorf("transação gravada no coordenador, replicação pendente; consulte o saldo antes de repetir")
	}
	for _, b := range CadeiaLocal.ObterBlocos() {
		for _, t := range b.Transacoes {
			if t.ID == tx.ID {
				return b, nil
			}
		}
	}
	return blockchain.Bloco{}, fmt.Errorf("transação ainda não sincronizada")
}
func buscarEnderecoRemoto(email string) (string, error) {
	muPeers.RLock()
	peers := make([]string, 0, len(PeersConsorcio))
	for p := range PeersConsorcio {
		peers = append(peers, p)
	}
	muPeers.RUnlock()
	encontrado := ""
	incompleto := false
	for _, p := range peers {
		resp, err := clienteHTTP.Get(p + "/api/ledger/endereco?email=" + url.QueryEscape(strings.TrimSpace(email)))
		if err != nil {
			incompleto = true
			continue
		}
		var v RespostaEndereco
		if resp.StatusCode == 200 {
			err = json.NewDecoder(resp.Body).Decode(&v)
			if err == nil && v.Endereco != "" {
				if encontrado != "" && encontrado != v.Endereco {
					resp.Body.Close()
					return "", fmt.Errorf("e-mail ambíguo; use o endereço VJ-...")
				}
				encontrado = v.Endereco
			} else {
				incompleto = true
			}
		} else if resp.StatusCode != 404 {
			incompleto = true
		}
		resp.Body.Close()
	}
	if incompleto {
		return "", fmt.Errorf("busca incompleta: servidor indisponível; use o endereço VJ-...")
	}
	if encontrado == "" {
		return "", fmt.Errorf("destinatário não encontrado")
	}
	return encontrado, nil
}

// coletarUsuariosConsorcio mapeia endereco -> email usando os usuários locais
// e consulta best-effort aos peers online (nunca bloqueia se algum peer estiver offline).
func coletarUsuariosConsorcio() map[string]string {
	mapa := make(map[string]string)

	mu.Lock()
	locais, err := carregarUsuariosProtegidos()
	mu.Unlock()
	if err == nil {
		for _, u := range locais {
			if end := strings.TrimSpace(u.Endereco); end != "" && strings.TrimSpace(u.Email) != "" {
				mapa[end] = u.Email
			}
		}
	}

	muPeers.RLock()
	peers := make([]string, 0, len(PeersConsorcio))
	for p := range PeersConsorcio {
		peers = append(peers, p)
	}
	muPeers.RUnlock()

	if len(peers) == 0 {
		return mapa
	}

	clienteRapido := &http.Client{Timeout: 600 * time.Millisecond, Transport: transporteHTTP}
	var (
		muMapa sync.Mutex
		wg     sync.WaitGroup
	)
	for _, p := range peers {
		wg.Add(1)
		go func(peerURL string) {
			defer wg.Done()
			resp, err := clienteRapido.Get(peerURL + "/api/ledger/usuarios")
			if err != nil || resp == nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var remotos []RespostaEndereco
			if json.NewDecoder(resp.Body).Decode(&remotos) != nil {
				return
			}
			muMapa.Lock()
			for _, u := range remotos {
				if end := strings.TrimSpace(u.Endereco); end != "" && strings.TrimSpace(u.Email) != "" {
					if _, existe := mapa[end]; !existe {
						mapa[end] = u.Email
					}
				}
			}
			muMapa.Unlock()
		}(p)
	}
	wg.Wait()
	return mapa
}
