package blockchain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Erros sentinela do protocolo de consenso distribuído.
var (
	ErrQuorumNaoAtingido      = errors.New("quórum mínimo de validadores não atingido")
	ErrValidadorNaoAutorizado = errors.New("validador não autorizado no consórcio")
	ErrPropostaRejeitada      = errors.New("bloco proposto rejeitado na validação")
	ErrCadeiaAdulterada       = errors.New("cadeia adulterada ou sem quórum válido")
	ErrSemTransacoesParaBloco = errors.New("nenhuma transação informada para compor o bloco")
)

// ConfigConsenso define os parâmetros de um nó validador no consórcio permissionado.
type ConfigConsenso struct {
	ValidadorID            string
	URLPropria             string // URL HTTP deste nó (habilita rodízio determinístico de proponente por altura com failover)
	Carteira               *Carteira
	Cadeia                 *Blockchain
	Peers                  []string              // URLs HTTP dos demais nós do consórcio
	TotalValidadores       int                   // Total de empresas do consórcio (ex.: 4 -> quórum BFT = 3)
	ValidadoresAutorizados map[string]string     // Opcional: mapa endereco -> chavePublicaHex dos nós autorizados
	AutorizarTransacao     func(Transacao) error // Opcional: validação extra de domínio (ex.: conclusão de reserva)
	TimeoutHTTP            time.Duration
	AlturaAtivacaoRodadas  uint64 // 0 mantém protocolo anterior; demais valores exigem certificado de rodada a partir desta altura
}

// IdentidadeNo descreve a identidade pública e o estado do topo da cadeia de um nó do consórcio.
type IdentidadeNo struct {
	ValidadorID       string `json:"validador_id"`
	Endereco          string `json:"endereco"`
	ChavePublica      string `json:"chave_publica"`
	Altura            int    `json:"altura"`
	HashTopo          string `json:"hash_topo"`
	QuorumMinimo      int    `json:"quorum_minimo"`
	AtivacaoRodadas   uint64 `json:"ativacao_rodadas,omitempty"`
	FalhaPersistencia bool   `json:"falha_persistencia,omitempty"`
}

// NoConsenso coordena a proposição de blocos, votação assinada (Ed25519),
// tolerância à queda de nós, sincronização pós-queda e rejeição automática de históricos adulterados.
type NoConsenso struct {
	mu                       sync.Mutex // Protege apenas estado local/cadeia/votos (NUNCA mantido durante I/O HTTP)
	muProposta               sync.Mutex // Serializa propostas originadas por este nó
	validadorID              string
	urlPropria               string
	carteira                 *Carteira
	cadeia                   *Blockchain
	peers                    []string
	totalValidadores         int
	validadoresAutorizados   map[string]string
	autorizarTransacao       func(Transacao) error
	propostasVotadas         map[uint64]Bloco
	votosEmitidos            map[uint64]string // indice -> hash votado (IMUTÁVEL: impede equivocação/voto duplo BFT)
	clienteHTTP              *http.Client
	alturaAtivacaoRodadas    uint64
	estadosRodadas           map[uint64]estadoRodada
	falhaPersistenciaRodadas bool
}

// QuorumMinimo calcula o número mínimo de assinaturas de validadores para confirmar um bloco.
// Para N=4 empresas (3f+1, f=1), retorna 3 (2f+1): tolera 1 nó fora do ar OU 1 nó adulterado.
// Para N=3, retorna 2 (maioria simples). Para N<=1, retorna 1.
func QuorumMinimo(totalValidadores int) int {
	if totalValidadores <= 1 {
		return 1
	}
	if totalValidadores == 2 {
		return 2
	}
	// Fórmula BFT: floor(2*N/3) + 1
	// N=3 -> 3? Não: para N=3, 2f+1 com f=1 é 3 (não tolera 1 queda).
	// Para N=3 usamos maioria simples (2); para N>=4 usamos BFT clássico (2*N/3 + 1):
	// N=4 -> 3, N=5 -> 4, N=6 -> 5, N=7 -> 5.
	if totalValidadores == 3 {
		return 2
	}
	return (2*totalValidadores)/3 + 1
}

// NovoNoConsenso inicializa um nó de consenso pronto para operar na rede P2P HTTP do consórcio.
func novoNoConsensoBase(cfg ConfigConsenso) (*NoConsenso, error) {
	if cfg.Carteira == nil {
		return nil, errors.New("carteira do validador é obrigatória para o consenso")
	}
	if cfg.Cadeia == nil {
		return nil, errors.New("instância da blockchain é obrigatória para o consenso")
	}
	if strings.TrimSpace(cfg.ValidadorID) == "" {
		return nil, errors.New("validadorID é obrigatório para o consenso")
	}

	peersLimpos := make([]string, 0, len(cfg.Peers))
	for _, p := range cfg.Peers {
		if u := strings.TrimRight(strings.TrimSpace(p), "/"); u != "" {
			peersLimpos = append(peersLimpos, u)
		}
	}

	total := cfg.TotalValidadores
	if total <= 0 {
		total = len(peersLimpos) + 1
	}

	autorizados := make(map[string]string, len(cfg.ValidadoresAutorizados))
	for end, pub := range cfg.ValidadoresAutorizados {
		if strings.TrimSpace(end) != "" && strings.TrimSpace(pub) != "" {
			autorizados[strings.TrimSpace(end)] = strings.TrimSpace(pub)
		}
	}

	timeout := cfg.TimeoutHTTP
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	dialTimeout := 500 * time.Millisecond
	if timeout < dialTimeout {
		dialTimeout = timeout
	}
	transporte := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: dialTimeout, KeepAlive: 15 * time.Second}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     30 * time.Second,
	}

	no := &NoConsenso{
		validadorID:            cfg.ValidadorID,
		urlPropria:             strings.TrimRight(strings.TrimSpace(cfg.URLPropria), "/"),
		carteira:               cfg.Carteira,
		cadeia:                 cfg.Cadeia,
		peers:                  peersLimpos,
		totalValidadores:       total,
		validadoresAutorizados: autorizados,
		autorizarTransacao:     cfg.AutorizarTransacao,
		votosEmitidos:          make(map[uint64]string),
		propostasVotadas:       make(map[uint64]Bloco),
		clienteHTTP:            &http.Client{Timeout: timeout, Transport: transporte},
		alturaAtivacaoRodadas:  cfg.AlturaAtivacaoRodadas,
		estadosRodadas:         make(map[uint64]estadoRodada),
	}
	if cfg.AlturaAtivacaoRodadas > 0 {
		if total != 4 || len(autorizados) != total || autorizados[cfg.Carteira.Endereco] != cfg.Carteira.ChavePublica {
			return nil, errors.New("consenso por rodadas exige quatro identidades autorizadas, incluindo a local")
		}
		for end, pub := range autorizados {
			derivado, err := DerivarEndereco(pub)
			if err != nil || derivado != end {
				return nil, errors.New("identidade autorizada inválida")
			}
		}
	}
	return no, nil
}

func NovoNoConsenso(cfg ConfigConsenso) (*NoConsenso, error) {
	no, err := novoNoConsensoBase(cfg)
	if err != nil {
		return nil, err
	}
	if err := no.ValidarCadeiaComQuorum(cfg.Cadeia.ObterBlocos()); err != nil {
		return nil, err
	}
	if err := no.carregarVotos(); err != nil {
		return nil, err
	}
	if cfg.AlturaAtivacaoRodadas > 0 {
		for altura := range no.votosEmitidos {
			if altura >= cfg.AlturaAtivacaoRodadas {
				return nil, errors.New("voto do protocolo anterior em altura reservada ao consenso por rodadas; conclua a migração coordenada")
			}
		}
		if err := no.carregarRodadas(); err != nil {
			return nil, err
		}
	}
	return no, nil
}

// DefinirURLPropria define a URL HTTP deste nó (para rodízio determinístico de proponente por altura).
func (n *NoConsenso) DefinirURLPropria(url string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.urlPropria = strings.TrimRight(strings.TrimSpace(url), "/")
}

// Quorum retorna o quórum mínimo exigido por este nó para confirmar blocos.
func (n *NoConsenso) Quorum() int {
	return QuorumMinimo(n.totalValidadores)
}

// AtualizarPeers atualiza a lista de URLs dos pares (útil quando os peers são configurados dinamicamente).
func (n *NoConsenso) AtualizarPeers(peers []string, totalValidadores int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	peersLimpos := make([]string, 0, len(peers))
	for _, p := range peers {
		if u := strings.TrimRight(strings.TrimSpace(p), "/"); u != "" {
			peersLimpos = append(peersLimpos, u)
		}
	}
	n.peers = peersLimpos
	if n.alturaAtivacaoRodadas > 0 {
		return
	}
	if totalValidadores > 0 {
		n.totalValidadores = totalValidadores
	} else {
		n.totalValidadores = len(peersLimpos) + 1
	}
}

// Identidade retorna o resumo público da identidade e do estado atual da cadeia deste nó.
func (n *NoConsenso) Identidade() IdentidadeNo {
	n.mu.Lock()
	falha := n.falhaPersistenciaRodadas
	n.mu.Unlock()
	topo := n.cadeia.UltimoBloco()
	return IdentidadeNo{
		ValidadorID:       n.validadorID,
		Endereco:          n.carteira.Endereco,
		ChavePublica:      n.carteira.ChavePublica,
		Altura:            n.cadeia.Altura(),
		HashTopo:          topo.Hash,
		QuorumMinimo:      n.Quorum(),
		AtivacaoRodadas:   n.alturaAtivacaoRodadas,
		FalhaPersistencia: falha,
	}
}

// ValidarQuorumBloco verifica se o bloco possui assinaturas válidas e distintas
// em quantidade >= QuorumMinimo, respeitando a lista de validadores autorizados (quando definida).
func (n *NoConsenso) ValidarQuorumBloco(bloco Bloco) error {
	if bloco.Indice == 0 {
		return nil
	}

	if n.usaRodadas(bloco.Indice) != (bloco.RodadaConsenso > 0) {
		return fmt.Errorf("%w: versão de consenso incompatível na altura %d", ErrCadeiaAdulterada, bloco.Indice)
	}
	if err := n.verificarValidadorAutorizado(bloco.ProponenteEndereco, bloco.ProponentePubKey); err != nil {
		return fmt.Errorf("proponente do bloco #%d rejeitado: %w", bloco.Indice, err)
	}

	vistos := make(map[string]bool)
	votosValidos := 0
	for i, voto := range bloco.Votos {
		if vistos[voto.Endereco] {
			return fmt.Errorf("bloco #%d contém voto duplicado de %s", bloco.Indice, voto.Endereco)
		}
		if err := n.verificarValidadorAutorizado(voto.Endereco, voto.ChavePublica); err != nil {
			return fmt.Errorf("voto #%d no bloco #%d rejeitado: %w", i, bloco.Indice, err)
		}
		if err := ValidarIdentidadeAssinada(voto.Endereco, voto.ChavePublica, bloco.bytesVotoConfirmacao(), voto.Assinatura); err != nil {
			return fmt.Errorf("assinatura inválida no voto #%d do bloco #%d: %w", i, bloco.Indice, err)
		}
		vistos[voto.Endereco] = true
		votosValidos++
	}

	quorum := n.Quorum()
	if votosValidos < quorum {
		return fmt.Errorf("%w: bloco #%d possui %d voto(s) válido(s), mínimo exigido %d",
			ErrQuorumNaoAtingido, bloco.Indice, votosValidos, quorum)
	}
	return nil
}

// ValidarCadeiaComQuorum valida integralmente estrutura, assinaturas, quórum de todos os blocos (>0)
// e coerência na máquina de estados (quando ativa).
func (n *NoConsenso) ValidarCadeiaComQuorum(blocos []Bloco) error {
	if err := ValidarCadeia(blocos); err != nil {
		return fmt.Errorf("%w: %v", ErrCadeiaAdulterada, err)
	}
	for i := 1; i < len(blocos); i++ {
		if err := n.ValidarQuorumBloco(blocos[i]); err != nil {
			return fmt.Errorf("%w: %v", ErrCadeiaAdulterada, err)
		}
	}
	if n.cadeia.Estado() != nil {
		if _, err := ReconstruirEstado(blocos, n.cadeia.emissores...); err != nil {
			return fmt.Errorf("%w: falha na máquina de estado: %v", ErrCadeiaAdulterada, err)
		}
	}
	return nil
}

// ProporEConfirmarBloco coordena a submissão de transações ao consórcio BFT (sem líder fixo):
// encaminha para o proponente ativo da visão atual com failover automático em caso de queda,
// garantindo serialização limpa, zero equivocação (1 voto por altura) e quórum BFT (3/4).
func (n *NoConsenso) ProporEConfirmarBloco(transacoes []Transacao) (Bloco, error) {
	if len(transacoes) == 0 {
		return Bloco{}, ErrSemTransacoesParaBloco
	}
	if !n.quorumDisponivel() {
		return Bloco{}, ErrQuorumNaoAtingido
	}

	// Se o nó conhece sua própria URL e peers, aplica visão determinística com failover automático
	nosOrdenados := n.listarNosOrdenados()
	if len(nosOrdenados) > 1 && n.urlPropria != "" {
		for _, alvo := range nosOrdenados {
			if alvo == n.urlPropria {
				b, err := n.proporLocalmente(transacoes)
				if n.usaRodadas(n.cadeia.UltimoBloco().Indice+1) && errors.Is(err, ErrQuorumNaoAtingido) {
					continue
				}
				return b, err
			}
			bloco, alcancou, err := n.encaminharSubmissaoPeer(alvo, transacoes)
			if !alcancou {
				// Failover automático: este nó está offline, tenta o próximo da visão!
				continue
			}
			if err != nil {
				if n.usaRodadas(n.cadeia.UltimoBloco().Indice+1) && errors.Is(err, ErrQuorumNaoAtingido) {
					continue
				}
				return Bloco{}, err
			}
			// Garante que a cadeia local já refletiu o bloco recém-confirmado
			if !mesmasTransacoes(bloco.Transacoes, transacoes) {
				return Bloco{}, ErrPropostaRejeitada
			}
			if err := n.ValidarQuorumBloco(bloco); err != nil {
				return Bloco{}, err
			}
			if err := n.ReceberBlocoConfirmado(bloco); err != nil {
				if _, syncErr := n.SincronizarComPeers(); syncErr != nil {
					return Bloco{}, syncErr
				}
				if err = n.ReceberBlocoConfirmado(bloco); err != nil {
					return Bloco{}, err
				}
			}
			return bloco, nil
		}
		return Bloco{}, ErrQuorumNaoAtingido
	}

	return n.proporLocalmente(transacoes)
}

func (n *NoConsenso) listarNosOrdenados() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.urlPropria == "" {
		return nil
	}
	vistos := map[string]bool{n.urlPropria: true}
	lista := []string{n.urlPropria}
	for _, p := range n.peers {
		if p != "" && !vistos[p] {
			vistos[p] = true
			lista = append(lista, p)
		}
	}
	sort.Strings(lista)
	return lista
}

func (n *NoConsenso) proporLocalmente(transacoes []Transacao) (Bloco, error) {
	if _, err := n.SincronizarComPeers(); err != nil {
		return Bloco{}, err
	}
	if n.usaRodadas(n.cadeia.UltimoBloco().Indice + 1) {
		return n.proporRodadas(transacoes)
	}
	return n.proporLegado(transacoes)
}

func (n *NoConsenso) proporLegado(transacoes []Transacao) (Bloco, error) {
	n.muProposta.Lock()
	defer n.muProposta.Unlock()

	// 1. Pré-validação de regras de domínio (fora do lock de cadeia)
	if n.autorizarTransacao != nil {
		for _, tx := range transacoes {
			if err := n.autorizarTransacao(tx); err != nil {
				return Bloco{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
			}
		}
	}

	for _, tx := range transacoes {
		if err := tx.ValidarAssinatura(); err != nil {
			return Bloco{}, err
		}
	}
	// Antes de emitir qualquer voto, sincroniza e verifica disponibilidade de quórum.
	if _, err := n.SincronizarComPeers(); err != nil {
		return Bloco{}, err
	}
	if b, ok := n.blocoDasTransacoes(transacoes); ok {
		if err := n.ValidarQuorumBloco(b); err != nil {
			return Bloco{}, err
		}
		return b, nil
	}
	if !n.quorumDisponivel() {
		return Bloco{}, ErrQuorumNaoAtingido
	}

	// Um novo proponente pode retomar uma proposta já votada por outro nó.
	topoConsultado := n.cadeia.UltimoBloco()
	remota, errBusca := n.buscarPropostaPendente(topoConsultado)
	if errBusca != nil {
		return Bloco{}, errBusca
	}

	// 2. Valida na máquina de estados e monta bloco candidato sob lock curto (sem I/O de rede)
	n.mu.Lock()
	topo := n.cadeia.UltimoBloco()
	if n.usaRodadas(topo.Indice + 1) {
		n.mu.Unlock()
		return Bloco{}, ErrPropostaRejeitada
	}
	bloco, existe := n.propostasVotadas[topo.Indice+1]
	var err error
	if !existe && remota != nil && remota.Indice == topo.Indice+1 && remota.HashAnterior == topo.Hash {
		bloco = *remota
	}
	if !existe && bloco.Hash == "" {
		bloco, err = NovoBloco(topo, transacoes, n.validadorID, n.carteira, time.Now().Unix())
	}
	if err == nil && !mesmasTransacoes(bloco.Transacoes, transacoes) {
		n.mu.Unlock()
		return Bloco{}, fmt.Errorf("%w: proposta pendente; reenvie as mesmas transações", ErrPropostaRejeitada)
	}
	if err != nil {
		n.mu.Unlock()
		return Bloco{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
	}
	if err := bloco.ValidarTimestampProposta(time.Now()); err != nil && !existe {
		n.mu.Unlock()
		return Bloco{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
	}
	if err := n.verificarValidadorAutorizado(bloco.ProponenteEndereco, bloco.ProponentePubKey); err != nil {
		n.mu.Unlock()
		return Bloco{}, err
	}
	if err := bloco.ValidarEstrutura(&topo); err != nil {
		n.mu.Unlock()
		return Bloco{}, err
	}
	if est := n.cadeia.Estado(); est != nil {
		if err := est.ValidarBloco(bloco); err != nil {
			n.mu.Unlock()
			return Bloco{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
		}
	}
	// Regra estrita de segurança BFT: um validador NUNCA vota em dois hashes distintos na mesma altura
	if hashVotado, jaVotou := n.votosEmitidos[bloco.Indice]; jaVotou && hashVotado != bloco.Hash {
		n.mu.Unlock()
		return Bloco{}, fmt.Errorf("%w: validador já votou em outro bloco na altura #%d", ErrPropostaRejeitada, bloco.Indice)
	}
	if err := n.persistirVoto(bloco); err != nil {
		n.mu.Unlock()
		return Bloco{}, err
	}
	n.mu.Unlock()

	// 3. Solicita votos assinados aos pares em paralelo (SEM segurar n.mu -> zero deadlock!)
	votosColetados := n.coletarVotosPeers(bloco)
	vistos := map[string]bool{}
	for _, v := range bloco.Votos {
		vistos[v.Endereco] = true
	}
	if !vistos[n.carteira.Endereco] {
		v, e := bloco.AssinarVoto(n.validadorID, n.carteira)
		if e != nil {
			return Bloco{}, e
		}
		bloco.Votos = append(bloco.Votos, v)
		vistos[v.Endereco] = true
	}
	for _, voto := range votosColetados {
		if vistos[voto.Endereco] {
			continue
		}
		if err := n.verificarValidadorAutorizado(voto.Endereco, voto.ChavePublica); err != nil {
			continue
		}
		if err := ValidarIdentidadeAssinada(voto.Endereco, voto.ChavePublica, []byte(bloco.Hash), voto.Assinatura); err != nil {
			continue
		}
		vistos[voto.Endereco] = true
		bloco.Votos = append(bloco.Votos, voto)
	}

	// 4. Exige quórum mínimo antes de confirmar
	if err := n.ValidarQuorumBloco(bloco); err != nil {
		return Bloco{}, err
	}

	// 5. Persiste localmente sob lock curto
	err = n.ReceberBlocoConfirmado(bloco)
	if err != nil {
		return Bloco{}, err
	}

	// 6. Propaga bloco confirmado (com todos os votos) para os demais nós (SEM segurar n.mu)
	n.propagarBlocoConfirmado(bloco)

	return bloco, nil
}

// AvaliarProposta valida um bloco proposto por outro nó e, se estiver íntegro e válido
// na máquina de estados, retorna o voto assinado deste validador.
// Aplica regra estrita BFT: NUNCA emite voto duplo para hashes diferentes na mesma altura.
func (n *NoConsenso) AvaliarProposta(bloco Bloco) (VotoValidador, error) {
	if n.usaRodadas(bloco.Indice) || bloco.RodadaConsenso != 0 {
		return VotoValidador{}, ErrPropostaRejeitada
	}
	if err := n.verificarValidadorAutorizado(bloco.ProponenteEndereco, bloco.ProponentePubKey); err != nil {
		return VotoValidador{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
	}

	if n.autorizarTransacao != nil {
		for _, tx := range bloco.Transacoes {
			if err := n.autorizarTransacao(tx); err != nil {
				return VotoValidador{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
			}
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	if hashVotado, jaVotou := n.votosEmitidos[bloco.Indice]; jaVotou && hashVotado != bloco.Hash {
		return VotoValidador{}, fmt.Errorf("%w: validador já votou em outro bloco na altura #%d", ErrPropostaRejeitada, bloco.Indice)
	}

	ultimo := n.cadeia.UltimoBloco()
	if err := bloco.ValidarEstrutura(&ultimo); err != nil {
		return VotoValidador{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
	}

	if err := bloco.ValidarTimestampProposta(time.Now()); err != nil && n.votosEmitidos[bloco.Indice] != bloco.Hash {
		return VotoValidador{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
	}
	if est := n.cadeia.Estado(); est != nil {
		if err := est.ValidarBloco(bloco); err != nil {
			return VotoValidador{}, fmt.Errorf("%w: %v", ErrPropostaRejeitada, err)
		}
	}

	voto, err := bloco.AssinarVoto(n.validadorID, n.carteira)
	if err != nil {
		return VotoValidador{}, err
	}
	if err := n.persistirVoto(bloco); err != nil {
		return VotoValidador{}, err
	}
	return voto, nil
}

// ReceberBlocoConfirmado valida estrutura, quórum de votos e máquina de estados de um bloco
// confirmado por outro nó, aplicando-o localmente de forma idempotente.
func (n *NoConsenso) ReceberBlocoConfirmado(bloco Bloco) error {
	n.mu.Lock()
	defer n.mu.Unlock()

	// Idempotência: se o bloco exato já está gravado neste índice, nada a fazer
	if existente, ok := n.cadeia.ObterBlocoPorIndice(bloco.Indice); ok {
		if existente.Hash == bloco.Hash {
			var anterior *Bloco
			if bloco.Indice > 0 {
				if b, ok := n.cadeia.ObterBlocoPorIndice(bloco.Indice - 1); ok {
					anterior = &b
				}
			}
			if err := bloco.ValidarEstrutura(anterior); err != nil {
				return err
			}
			return n.ValidarQuorumBloco(bloco)
		}
		return fmt.Errorf("%w: conflito de hash no índice #%d", ErrCadeiaAdulterada, bloco.Indice)
	}

	if err := n.ValidarQuorumBloco(bloco); err != nil {
		return err
	}

	return n.cadeia.AdicionarBloco(bloco)
}

// SincronizarComPeers consulta a cadeia de todos os peers online, rejeita automaticamente
// qualquer cadeia adulterada ou sem quórum e adota a cadeia válida mais longa.
// Retorna true se a cadeia local foi atualizada.
func (n *NoConsenso) SincronizarComPeers() (bool, error) {
	n.mu.Lock()
	peers := append([]string(nil), n.peers...)
	n.mu.Unlock()

	var (
		melhorCadeia []Bloco
		wg           sync.WaitGroup
		muSync       sync.Mutex
	)
	alturaAtual := n.cadeia.Altura()

	for _, peerURL := range peers {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			cadeiaPeer, err := n.buscarCadeiaPeer(url)
			if err != nil {
				return // Peer offline ou indisponível
			}
			if len(cadeiaPeer) <= alturaAtual {
				return
			}
			// Rejeita automaticamente qualquer cadeia adulterada, com assinatura inválida ou sem quórum
			if err := n.ValidarCadeiaComQuorum(cadeiaPeer); err != nil {
				return
			}
			muSync.Lock()
			if len(cadeiaPeer) > len(melhorCadeia) && len(cadeiaPeer) > alturaAtual {
				melhorCadeia = cadeiaPeer
			}
			muSync.Unlock()
		}(peerURL)
	}
	wg.Wait()

	if len(melhorCadeia) == 0 {
		return false, nil
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	local := n.cadeia.ObterBlocos()
	if len(melhorCadeia) <= len(local) {
		return false, nil
	}
	for i, b := range local {
		if b.Hash != melhorCadeia[i].Hash {
			return false, ErrCadeiaAdulterada
		}
	}
	if err := n.cadeia.SubstituirCadeia(melhorCadeia); err != nil {
		return false, err
	}
	return true, nil
}

// ============================================================================
// Comunicação HTTP P2P do Consenso
// ============================================================================

// RegistrarRotasHTTP acopla os endpoints REST da blockchain ao mux do servidor da empresa.
func (n *NoConsenso) RegistrarRotasHTTP(mux *http.ServeMux) {
	n.registrarRotasRodadas(mux)
	mux.HandleFunc("/api/blockchain/identidade", n.handlerIdentidade)
	mux.HandleFunc("/api/blockchain/pendente", n.handlerPendente)
	mux.HandleFunc("/api/blockchain/submeter", n.handlerSubmeter)
	mux.HandleFunc("/api/blockchain/propor", n.handlerPropor)
	mux.HandleFunc("/api/blockchain/confirmar", n.handlerConfirmar)
	mux.HandleFunc("/api/blockchain/cadeia", n.handlerCadeia)
	mux.HandleFunc(rotaRestauracao, n.handlerRestauracao)
	mux.HandleFunc("/api/blockchain/estado", n.handlerEstado)
	mux.HandleFunc("/api/blockchain/auditoria/usuario", n.handlerAuditoriaUsuario)
	mux.HandleFunc("/api/blockchain/auditoria/itinerario", n.handlerAuditoriaItinerario)
}

func (n *NoConsenso) handlerSubmeter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	var txs []Transacao
	if err := json.NewDecoder(r.Body).Decode(&txs); err != nil {
		http.Error(w, "transações JSON inválidas", http.StatusBadRequest)
		return
	}
	bloco, err := n.proporLocalmente(txs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(bloco)
}

func (n *NoConsenso) encaminharSubmissaoPeer(peerURL string, txs []Transacao) (Bloco, bool, error) {
	payload, err := json.Marshal(txs)
	if err != nil {
		return Bloco{}, true, err
	}
	// Uma submissão por rodadas pode executar várias fases e novas tentativas.
	// O timeout curto de cada chamada P2P não deve abortar a submissão inteira.
	cliente := n.clienteHTTP
	if n.usaRodadas(n.cadeia.UltimoBloco().Indice + 1) {
		c := *n.clienteHTTP
		c.Timeout = 20 * n.clienteHTTP.Timeout
		cliente = &c
	}
	resp, err := cliente.Post(peerURL+"/api/blockchain/submeter", "application/json", bytes.NewReader(payload))
	if err != nil || resp == nil {
		return Bloco{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := strings.TrimSpace(string(bodyBytes))
		if strings.Contains(msg, ErrQuorumNaoAtingido.Error()) {
			return Bloco{}, true, fmt.Errorf("%w: %s", ErrQuorumNaoAtingido, msg)
		}
		return Bloco{}, true, fmt.Errorf("%w: %s", ErrPropostaRejeitada, msg)
	}
	var bloco Bloco
	if err := json.NewDecoder(resp.Body).Decode(&bloco); err != nil {
		return Bloco{}, true, err
	}
	return bloco, true, nil
}

func (n *NoConsenso) handlerIdentidade(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(n.Identidade())
}

func (n *NoConsenso) handlerPropor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	var bloco Bloco
	if err := json.NewDecoder(r.Body).Decode(&bloco); err != nil {
		http.Error(w, "bloco JSON inválido", http.StatusBadRequest)
		return
	}
	voto, err := n.AvaliarProposta(bloco)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(voto)
}

func (n *NoConsenso) handlerConfirmar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	var bloco Bloco
	if err := json.NewDecoder(r.Body).Decode(&bloco); err != nil {
		http.Error(w, "bloco JSON inválido", http.StatusBadRequest)
		return
	}
	if err := n.ReceberBlocoConfirmado(bloco); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "CONFIRMADO",
		"indice": bloco.Indice,
		"hash":   bloco.Hash,
	})
}

func (n *NoConsenso) handlerCadeia(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(n.cadeia.ObterBlocos())
}

func (n *NoConsenso) handlerEstado(w http.ResponseWriter, r *http.Request) {
	est := n.cadeia.Estado()
	if est == nil {
		http.Error(w, "máquina de estado não habilitada", http.StatusNotFound)
		return
	}
	snap := est.Snapshot()
	topo := n.cadeia.UltimoBloco()
	snap.Altura = n.cadeia.Altura()
	snap.HashTopo = topo.Hash

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snap)
}

func (n *NoConsenso) handlerAuditoriaUsuario(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	endereco := strings.TrimSpace(r.URL.Query().Get("endereco"))
	aud, err := n.cadeia.AuditarUsuario(endereco)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(aud)
}

func (n *NoConsenso) handlerAuditoriaItinerario(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	reservaID := strings.TrimSpace(r.URL.Query().Get("reserva_id"))
	aud, err := n.cadeia.AuditarItinerario(reservaID)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrEscrowInexistente) {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(aud)
}

func (n *NoConsenso) coletarVotosPeers(bloco Bloco) []VotoValidador {
	payload, err := json.Marshal(bloco)
	if err != nil {
		return nil
	}

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		votos []VotoValidador
	)

	for _, peerURL := range n.peers {
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			resp, err := n.clienteHTTP.Post(url+"/api/blockchain/propor", "application/json", bytes.NewReader(payload))
			if err != nil || resp == nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var voto VotoValidador
			if err := json.NewDecoder(resp.Body).Decode(&voto); err != nil {
				return
			}
			mu.Lock()
			votos = append(votos, voto)
			mu.Unlock()
		}(peerURL)
	}
	wg.Wait()
	return votos
}

func (n *NoConsenso) propagarBlocoConfirmado(bloco Bloco) {
	payload, err := json.Marshal(bloco)
	if err != nil {
		return
	}

	concluidos := make(chan struct{}, len(n.peers))
	for _, peerURL := range n.peers {
		go func(url string) {
			defer func() { concluidos <- struct{}{} }()
			resp, err := n.clienteHTTP.Post(url+"/api/blockchain/confirmar", "application/json", bytes.NewReader(payload))
			if err == nil && resp != nil {
				resp.Body.Close()
			}
		}(peerURL)
	}
	// Aguarda os peers rápidos (ou até 300ms) sem prender a resposta ao cliente por causa de nó offline.
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	for i := 0; i < len(n.peers); i++ {
		select {
		case <-concluidos:
		case <-timer.C:
			return
		}
	}
}

func (n *NoConsenso) buscarCadeiaPeer(peerURL string) ([]Bloco, error) {
	resp, err := n.clienteHTTP.Get(peerURL + "/api/blockchain/cadeia")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status HTTP %d ao consultar cadeia em %s", resp.StatusCode, peerURL)
	}
	var blocos []Bloco
	if err := json.NewDecoder(resp.Body).Decode(&blocos); err != nil {
		return nil, err
	}
	return blocos, nil
}

func (n *NoConsenso) verificarValidadorAutorizado(endereco, chavePublica string) error {
	if len(n.validadoresAutorizados) == 0 {
		return nil
	}
	pubEsperada, ok := n.validadoresAutorizados[endereco]
	if !ok || pubEsperada != chavePublica {
		return fmt.Errorf("%w: %s", ErrValidadorNaoAutorizado, endereco)
	}
	return nil
}
