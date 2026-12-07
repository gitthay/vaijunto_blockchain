package blockchain

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
)

// ErrRecuperacaoAguardandoPeers indica que o nó deve permanecer fora de serviço.
var ErrRecuperacaoAguardandoPeers = errors.New("recuperação da blockchain aguarda os demais validadores")

// AbrirBlockchainPermissionada valida o histórico antes de disponibilizar o nó.
// Não altera chaves nem registros de consenso. A recuperação é feita exclusivamente
// no boot, antes de iniciar os servidores TCP e HTTP.
func AbrirBlockchainPermissionada(path string, emissores []string, cfg ConfigConsenso) (*Blockchain, string, error) {
	bc := &Blockchain{caminhoArquivo: path, emissores: append([]string(nil), emissores...), estado: NovoEstado(emissores...)}
	cfg.Cadeia = bc
	n, err := novoNoConsensoBase(cfg)
	if err != nil {
		return nil, "", err
	}
	dados, err := os.ReadFile(path)
	ausente := errors.Is(err, os.ErrNotExist)
	if err != nil && !ausente {
		return nil, "", err
	}
	var local []Bloco
	if ausente {
		// Arquivo ausente com registros de votação não é uma instalação nova.
		novo := true
		for _, sufixo := range []string{".votos.json", ".rodadas.json"} {
			if _, e := os.Stat(path + sufixo); e == nil {
				novo = false
			} else if !errors.Is(e, os.ErrNotExist) {
				return nil, "", e
			}
		}
		if _, e := os.Stat(bc.ArquivoEstado()); e == nil {
			novo = false
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, "", e
		}
		if novo {
			local = []Bloco{CriarBlocoGenesis()}
		}
	} else if json.Unmarshal(dados, &local) != nil {
		local = nil
	}
	if len(local) > 0 && n.ValidarCadeiaComQuorum(local) == nil {
		bc.blocos = local
		bc.estado, err = ReconstruirEstado(local, emissores...)
		if err != nil {
			return nil, "", err
		}
		if _, err = NovoNoConsenso(cfg); err != nil {
			return nil, "", err
		}
		if ausente {
			if err = bc.salvarSemLock(); err != nil {
				return nil, "", err
			}
		}
		bc.salvarEstadoSemLock()
		return bc, "", nil
	}
	// Só recuperamos em um consórcio de quatro identidades previamente autorizadas.
	if cfg.TotalValidadores != 4 || len(cfg.ValidadoresAutorizados) != 4 || len(n.peers) != 3 || cfg.ValidadoresAutorizados[cfg.Carteira.Endereco] != cfg.Carteira.ChavePublica {
		return nil, "", fmt.Errorf("%w: recuperação exige quatro validadores autorizados", ErrCadeiaAdulterada)
	}
	vistos := map[string]bool{}
	for _, p := range n.peers {
		if p == n.urlPropria || vistos[p] {
			return nil, "", errors.New("peers de recuperação duplicados ou locais")
		}
		vistos[p] = true
	}
	// A cópia é criada imediatamente, mesmo se os pares estiverem indisponíveis.
	// O original permanece no caminho ativo até a substituição atômica, mas
	// nunca é servido: nenhum listener é aberto durante a recuperação.
	backup := ""
	if !ausente {
		backup, err = isolarHistorico(path, dados)
		if err != nil {
			return nil, "", err
		}
	}
	// Preserva o prefixo que ainda tem certificados e estado válidos.
	var prefixo []Bloco
	estadoPrefixo := NovoEstado(emissores...)
	for i, bloco := range local {
		var anterior *Bloco
		if i > 0 {
			anterior = &local[i-1]
		}
		if bloco.Indice != uint64(i) || bloco.ValidarEstrutura(anterior) != nil || n.ValidarQuorumBloco(bloco) != nil {
			break
		}
		if i > 0 && estadoPrefixo.AplicarBloco(bloco) != nil {
			break
		}
		prefixo = local[:i+1]
	}
	var melhor []Bloco
	validos := map[string]bool{}
	for _, p := range n.peers {
		cadeia, identidade, e := n.buscarHistoricoRecuperacao(p)
		if e != nil || validos[identidade] || n.ValidarCadeiaComQuorum(cadeia) != nil {
			continue
		}
		if !historicosCompativeis(prefixo, cadeia) || !historicosCompativeis(melhor, cadeia) {
			return nil, backup, fmt.Errorf("%w: certificados conflitantes durante recuperação", ErrCadeiaAdulterada)
		}
		validos[identidade] = true
		if len(cadeia) > len(melhor) {
			melhor = cadeia
		}
	}
	// Política conservadora: os três outros endpoints devem responder com históricos
	// válidos e compatíveis. Não reduz o quórum nem restaura de uma fonte isolada.
	if len(validos) != 3 || len(melhor) < len(prefixo) {
		return nil, backup, ErrRecuperacaoAguardandoPeers
	}
	bc.blocos = melhor
	bc.estado, err = ReconstruirEstado(melhor, emissores...)
	if err != nil {
		return nil, "", err
	}
	// Verifica os registros locais de votação e rodada contra o histórico recuperado.
	if _, err = NovoNoConsenso(cfg); err != nil {
		return nil, backup, fmt.Errorf("registros de consenso incompatíveis com a restauração: %w", err)
	}
	dadosRestaurados, err := json.MarshalIndent(bc.blocos, "", "  ")
	if err != nil {
		return nil, backup, err
	}
	if err = gravarVotos(path, dadosRestaurados); err != nil {
		return nil, backup, err
	}
	if err = sincronizarDiretorio(filepath.Dir(path)); err != nil {
		return nil, backup, err
	}
	bc.salvarEstadoSemLock()
	return bc, backup, nil
}

func historicosCompativeis(a, b []Bloco) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i].Hash != b[i].Hash {
			return false
		}
	}
	return true
}

// Nome determinístico evita multiplicar backups enquanto o nó aguarda a rede.
func isolarHistorico(path string, dados []byte) (string, error) {
	backup := fmt.Sprintf("%s.adulterado.%x", path, sha256.Sum256(dados))
	anterior, err := os.ReadFile(backup)
	if err == nil {
		if !bytes.Equal(anterior, dados) {
			return "", errors.New("cópia de quarentena inconsistente")
		}
		if err = sincronizarDiretorio(filepath.Dir(path)); err != nil {
			return "", err
		}
		return backup, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err = gravarVotos(backup, dados); err != nil {
		return "", err
	}
	if err = sincronizarDiretorio(filepath.Dir(path)); err != nil {
		return "", err
	}
	return backup, nil
}
func sincronizarDiretorio(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Resposta autenticada com desafio novo: não aceita replay de histórico antigo
// nem conta várias URLs que respondem com a mesma identidade de validador.
const rotaRestauracao = "/api/blockchain/recuperacao"

type provaHistorico struct {
	Desafio    string `json:"desafio"`
	Endereco   string `json:"endereco"`
	Publica    string `json:"publica"`
	Altura     int    `json:"altura"`
	HashTopo   string `json:"hash_topo"`
	Ativacao   uint64 `json:"ativacao"`
	Assinatura string `json:"assinatura"`
}

func (p provaHistorico) bytes() []byte { p.Assinatura = ""; return bytesDominio("RECUPERACAO", p) }

type respostaHistorico struct {
	Prova  provaHistorico `json:"prova"`
	Blocos []Bloco        `json:"blocos"`
}

func (n *NoConsenso) responderHistorico(desafio string, blocos []Bloco) (respostaHistorico, error) {
	if len(blocos) == 0 {
		return respostaHistorico{}, ErrCadeiaAdulterada
	}
	p := provaHistorico{Desafio: desafio, Endereco: n.carteira.Endereco, Publica: n.carteira.ChavePublica, Altura: len(blocos), HashTopo: blocos[len(blocos)-1].Hash, Ativacao: n.alturaAtivacaoRodadas}
	var err error
	p.Assinatura, err = AssinarDados(n.carteira.ChavePrivada, p.bytes())
	return respostaHistorico{Prova: p, Blocos: blocos}, err
}
func (n *NoConsenso) handlerRestauracao(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	desafio := r.URL.Query().Get("desafio")
	b, err := hex.DecodeString(desafio)
	if err != nil || len(b) != 32 {
		http.Error(w, "desafio inválido", http.StatusBadRequest)
		return
	}
	resposta, err := n.responderHistorico(desafio, n.cadeia.ObterBlocos())
	if err != nil {
		http.Error(w, "histórico indisponível", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resposta)
}
func (n *NoConsenso) buscarHistoricoRecuperacao(peer string) ([]Bloco, string, error) {
	var desafioBytes [32]byte
	if _, err := rand.Read(desafioBytes[:]); err != nil {
		return nil, "", err
	}
	desafio := hex.EncodeToString(desafioBytes[:])
	resp, err := n.clienteHTTP.Get(peer + rotaRestauracao + "?desafio=" + desafio)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("peer retornou HTTP %d", resp.StatusCode)
	}
	var r respostaHistorico
	if err = json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, "", err
	}
	p := r.Prova
	if p.Desafio != desafio || p.Endereco == n.carteira.Endereco || p.Ativacao != n.alturaAtivacaoRodadas || len(r.Blocos) == 0 || p.Altura != len(r.Blocos) || p.HashTopo != r.Blocos[len(r.Blocos)-1].Hash {
		return nil, "", ErrCadeiaAdulterada
	}
	if err = n.verificarAssinaturaRodada(p.Endereco, p.Publica, p.bytes(), p.Assinatura); err != nil {
		return nil, "", err
	}
	return r.Blocos, p.Endereco, nil
}
