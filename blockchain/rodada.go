package blockchain

// Consenso por rodadas: mudança de rodada certificada, preparação e confirmação.
// Os certificados são separados por domínio de assinatura e por rodada.
import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type pedidoRodada struct {
	Altura      uint64 `json:"altura"`
	Anterior    string `json:"anterior"`
	Rodada      uint64 `json:"rodada"`
	Coordenador string `json:"coordenador"`
	Publica     string `json:"publica"`
	Assinatura  string `json:"assinatura"`
}
type votoPreparo struct {
	Endereco   string `json:"endereco"`
	Publica    string `json:"publica"`
	Assinatura string `json:"assinatura"`
}
type certificadoPreparo struct {
	Rodada uint64        `json:"rodada"`
	Bloco  Bloco         `json:"bloco"`
	Votos  []votoPreparo `json:"votos"`
}
type mudancaRodada struct {
	Pedido     pedidoRodada        `json:"pedido"`
	Endereco   string              `json:"endereco"`
	Publica    string              `json:"publica"`
	Preparado  *certificadoPreparo `json:"preparado,omitempty"`
	Assinatura string              `json:"assinatura"`
}
type propostaRodada struct {
	Pedido     pedidoRodada    `json:"pedido"`
	Mudancas   []mudancaRodada `json:"mudancas"`
	Bloco      Bloco           `json:"bloco"`
	Assinatura string          `json:"assinatura"`
}
type estadoRodada struct {
	Mudanca    mudancaRodada       `json:"mudanca"`
	Preparado  *certificadoPreparo `json:"preparado,omitempty"`
	Candidato  *Bloco              `json:"candidato,omitempty"`
	RodadaVoto uint64              `json:"rodada_voto,omitempty"`
	Voto       *votoPreparo        `json:"voto,omitempty"`
}

func (n *NoConsenso) usaRodadas(altura uint64) bool {
	return n.alturaAtivacaoRodadas > 0 && altura >= n.alturaAtivacaoRodadas
}
func bytesDominio(dominio string, v interface{}) []byte {
	// Todos os tipos aqui são estruturas sem mapas e serializáveis.
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return append([]byte("VAIJUNTO/CONSENSO/V2/"+dominio+"\n"), b...)
}
func (p pedidoRodada) bytes() []byte  { p.Assinatura = ""; return bytesDominio("RODADA", p) }
func (m mudancaRodada) bytes() []byte { m.Assinatura = ""; return bytesDominio("MUDANCA", m) }
func (p propostaRodada) bytes() []byte {
	return bytesDominio("PROPOSTA", struct {
		Pedido pedidoRodada
		Hash   string
	}{p.Pedido, p.Bloco.Hash})
}
func bytesFase(dominio string, b Bloco, r uint64) []byte {
	return bytesDominio(dominio, struct {
		Altura   uint64
		Anterior string
		Rodada   uint64
		Hash     string
	}{b.Indice, b.HashAnterior, r, b.Hash})
}
func (b Bloco) bytesVotoConfirmacao() []byte {
	if b.RodadaConsenso == 0 {
		return []byte(b.Hash)
	}
	return bytesFase("CONFIRMACAO", b, b.RodadaConsenso)
}
func (n *NoConsenso) verificarAssinaturaRodada(end, pub string, dados []byte, assinatura string) error {
	if err := n.verificarValidadorAutorizado(end, pub); err != nil {
		return err
	}
	return ValidarIdentidadeAssinada(end, pub, dados, assinatura)
}
func (n *NoConsenso) validarPedidoRodada(p pedidoRodada, topo Bloco) error {
	if p.Rodada == 0 || p.Rodada == ^uint64(0) || !n.usaRodadas(p.Altura) || p.Altura != topo.Indice+1 || p.Anterior != topo.Hash {
		return ErrPropostaRejeitada
	}
	return n.verificarAssinaturaRodada(p.Coordenador, p.Publica, p.bytes(), p.Assinatura)
}
func (n *NoConsenso) validarCandidatoRodada(b Bloco, topo Bloco) error {
	if b.RodadaConsenso != 0 || len(b.Votos) != 0 || len(b.Transacoes) == 0 {
		return ErrPropostaRejeitada
	}
	if err := b.ValidarEstrutura(&topo); err != nil {
		return err
	}
	return n.verificarValidadorAutorizado(b.ProponenteEndereco, b.ProponentePubKey)
}
func (n *NoConsenso) validarPreparo(c certificadoPreparo, topo Bloco) error {
	if c.Rodada == 0 || !n.usaRodadas(c.Bloco.Indice) {
		return ErrPropostaRejeitada
	}
	if err := n.validarCandidatoRodada(c.Bloco, topo); err != nil {
		return err
	}
	vistos := map[string]bool{}
	for _, v := range c.Votos {
		if vistos[v.Endereco] {
			return ErrPropostaRejeitada
		}
		if err := n.verificarAssinaturaRodada(v.Endereco, v.Publica, bytesFase("PREPARO", c.Bloco, c.Rodada), v.Assinatura); err != nil {
			return err
		}
		vistos[v.Endereco] = true
	}
	if len(vistos) < n.Quorum() {
		return ErrQuorumNaoAtingido
	}
	return nil
}
func (n *NoConsenso) validarMudanca(m mudancaRodada, topo Bloco) error {
	if err := n.validarPedidoRodada(m.Pedido, topo); err != nil {
		return err
	}
	if err := n.verificarAssinaturaRodada(m.Endereco, m.Publica, m.bytes(), m.Assinatura); err != nil {
		return err
	}
	if m.Preparado != nil {
		if m.Preparado.Rodada >= m.Pedido.Rodada {
			return ErrPropostaRejeitada
		}
		return n.validarPreparo(*m.Preparado, topo)
	}
	return nil
}

// O certificado de maior rodada preparada prevalece. Empates contraditórios
// são rejeitados; sem certificado, uma proposta nova pode substituir votos de preparo isolados.
func (n *NoConsenso) selecionarPreparado(p pedidoRodada, ms []mudancaRodada, topo Bloco) (*certificadoPreparo, error) {
	if err := n.validarPedidoRodada(p, topo); err != nil {
		return nil, err
	}
	vistos := map[string]bool{}
	var maior *certificadoPreparo
	for _, m := range ms {
		if m.Pedido != p || vistos[m.Endereco] {
			return nil, ErrPropostaRejeitada
		}
		if err := n.validarMudanca(m, topo); err != nil {
			return nil, err
		}
		vistos[m.Endereco] = true
		if c := m.Preparado; c != nil {
			if maior == nil || c.Rodada > maior.Rodada {
				maior = c
			} else if c.Rodada == maior.Rodada && c.Bloco.Hash != maior.Bloco.Hash {
				return nil, ErrCadeiaAdulterada
			}
		}
	}
	if len(vistos) < n.Quorum() {
		return nil, ErrQuorumNaoAtingido
	}
	return maior, nil
}
func (n *NoConsenso) validarPropostaRodada(p propostaRodada, topo Bloco) error {
	maior, err := n.selecionarPreparado(p.Pedido, p.Mudancas, topo)
	if err != nil {
		return err
	}
	if err = n.verificarAssinaturaRodada(p.Pedido.Coordenador, p.Pedido.Publica, p.bytes(), p.Assinatura); err != nil {
		return err
	}
	if err = n.validarCandidatoRodada(p.Bloco, topo); err != nil {
		return err
	}
	if maior != nil {
		if p.Bloco.Hash != maior.Bloco.Hash {
			return fmt.Errorf("%w: proposta não preserva o certificado preparado", ErrPropostaRejeitada)
		}
	} else {
		if p.Bloco.ProponenteEndereco != p.Pedido.Coordenador {
			return ErrPropostaRejeitada
		}
		if err = p.Bloco.ValidarTimestampProposta(time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// Toda promessa, preparo e certificado conhecido é gravado antes da resposta.
// Em falha transitória de escrita (ex.: trava momentânea de antivírus/OneDrive no volume),
// reverte o estado em memória e recusa o voto com segurança; só trava o nó se o fsync
// pós-substituição falhar de forma irrecuperável.
func (n *NoConsenso) salvarRodada(altura uint64, e estadoRodada) error {
	if n.falhaPersistenciaRodadas {
		return errors.New("persistência de rodadas indisponível")
	}
	anterior, existia := n.estadosRodadas[altura]
	n.estadosRodadas[altura] = e
	dados, err := json.Marshal(n.estadosRodadas)
	caminho := n.cadeia.caminhoArquivo + ".rodadas.json"
	if err != nil {
		if existia {
			n.estadosRodadas[altura] = anterior
		} else {
			delete(n.estadosRodadas, altura)
		}
		return fmt.Errorf("serialização de rodadas: %w", err)
	}
	if err = gravarVotos(caminho, dados); err != nil {
		if existia {
			n.estadosRodadas[altura] = anterior
		} else {
			delete(n.estadosRodadas, altura)
		}
		fmt.Fprintf(os.Stderr, "[CONSENSO ERRO] falha ao gravar rodadas (altura=%d): %v\n", altura, err)
		return fmt.Errorf("persistência de rodadas: %w", err)
	}
	if err = sincronizarDiretorio(filepath.Dir(caminho)); err != nil {
		n.falhaPersistenciaRodadas = true
		fmt.Fprintf(os.Stderr, "[CONSENSO ERRO] falha ao sincronizar diretório de rodadas (altura=%d): %v\n", altura, err)
		return fmt.Errorf("persistência de rodadas: %w", err)
	}
	return nil
}
func (n *NoConsenso) carregarRodadas() error {
	dados, err := os.ReadFile(n.cadeia.caminhoArquivo + ".rodadas.json")
	if errors.Is(err, os.ErrNotExist) {
		// Se este nó assinou um bloco confirmado V2, a perda do registro é detectável.
		for _, b := range n.cadeia.ObterBlocos() {
			if n.usaRodadas(b.Indice) {
				for _, v := range b.Votos {
					if v.Endereco == n.carteira.Endereco {
						return errors.New("registro de rodadas ausente para validador que já confirmou blocos")
					}
				}
			}
		}
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(dados, &n.estadosRodadas); err != nil {
		return err
	}
	if n.estadosRodadas == nil {
		return errors.New("registro de rodadas nulo")
	}
	for a, e := range n.estadosRodadas {
		if a == 0 || !n.usaRodadas(a) || e.Mudanca.Pedido.Altura != a || e.Mudanca.Endereco != n.carteira.Endereco {
			return errors.New("registro de rodada inválido")
		}
		topo, ok := n.cadeia.ObterBlocoPorIndice(a - 1)
		if !ok {
			return errors.New("registro de rodada sem bloco anterior")
		}
		if err = n.validarMudanca(e.Mudanca, topo); err != nil {
			return err
		}
		if e.Preparado != nil {
			if e.Preparado.Rodada > e.Mudanca.Pedido.Rodada {
				return ErrCadeiaAdulterada
			}
			if err = n.validarPreparo(*e.Preparado, topo); err != nil {
				return err
			}
		}
		if e.Mudanca.Preparado != nil && (e.Preparado == nil || e.Preparado.Rodada < e.Mudanca.Preparado.Rodada || (e.Preparado.Rodada == e.Mudanca.Preparado.Rodada && e.Preparado.Bloco.Hash != e.Mudanca.Preparado.Bloco.Hash)) {
			return ErrCadeiaAdulterada
		}
		if e.Voto != nil {
			if e.Candidato == nil || e.RodadaVoto == 0 || e.RodadaVoto > e.Mudanca.Pedido.Rodada || e.Voto.Endereco != n.carteira.Endereco {
				return ErrCadeiaAdulterada
			}
			if err = n.validarCandidatoRodada(*e.Candidato, topo); err != nil {
				return err
			}
			if err = n.verificarAssinaturaRodada(e.Voto.Endereco, e.Voto.Publica, bytesFase("PREPARO", *e.Candidato, e.RodadaVoto), e.Voto.Assinatura); err != nil {
				return err
			}
		} else if e.Candidato != nil || e.RodadaVoto != 0 {
			return ErrCadeiaAdulterada
		}
	}
	// Detecta a remoção de registros relativos a certificados locais confirmados.
	for _, b := range n.cadeia.ObterBlocos() {
		if n.usaRodadas(b.Indice) {
			for _, v := range b.Votos {
				if v.Endereco == n.carteira.Endereco {
					e, ok := n.estadosRodadas[b.Indice]
					if !ok || e.Mudanca.Pedido.Rodada < b.RodadaConsenso {
						return ErrCadeiaAdulterada
					}
				}
			}
		}
	}
	return nil
}
func (n *NoConsenso) prometerRodada(p pedidoRodada) (mudancaRodada, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.falhaPersistenciaRodadas {
		return mudancaRodada{}, ErrPropostaRejeitada
	}
	topo := n.cadeia.UltimoBloco()
	if err := n.validarPedidoRodada(p, topo); err != nil {
		return mudancaRodada{}, err
	}
	e := n.estadosRodadas[p.Altura]
	if p.Rodada < e.Mudanca.Pedido.Rodada {
		return mudancaRodada{}, ErrPropostaRejeitada
	}
	if p.Rodada == e.Mudanca.Pedido.Rodada {
		if e.Mudanca.Pedido != p {
			return mudancaRodada{}, ErrPropostaRejeitada
		}
		return e.Mudanca, nil
	}
	m := mudancaRodada{Pedido: p, Endereco: n.carteira.Endereco, Publica: n.carteira.ChavePublica, Preparado: e.Preparado}
	sig, err := AssinarDados(n.carteira.ChavePrivada, m.bytes())
	if err != nil {
		return mudancaRodada{}, err
	}
	m.Assinatura = sig
	e.Mudanca = m
	if err = n.salvarRodada(p.Altura, e); err != nil {
		return mudancaRodada{}, err
	}
	return m, nil
}
func (n *NoConsenso) prepararRodada(p propostaRodada) (votoPreparo, error) {
	// A autorização externa pode consultar outros servidores: fora do lock.
	topo := n.cadeia.UltimoBloco()
	if err := n.validarPropostaRodada(p, topo); err != nil {
		return votoPreparo{}, err
	}
	// Um certificado de preparo anterior já comprova autorização por quórum.
	// Repetir a consulta externa poderia impedir a recuperação após a queda
	// do coordenador da reserva; a máquina de estados continua sendo validada.
	maior, err := n.selecionarPreparado(p.Pedido, p.Mudancas, topo)
	if err != nil {
		return votoPreparo{}, err
	}
	if maior == nil && n.autorizarTransacao != nil {
		for _, tx := range p.Bloco.Transacoes {
			if err := n.autorizarTransacao(tx); err != nil {
				return votoPreparo{}, err
			}
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.falhaPersistenciaRodadas {
		return votoPreparo{}, ErrPropostaRejeitada
	}
	topo = n.cadeia.UltimoBloco()
	if err := n.validarPropostaRodada(p, topo); err != nil {
		return votoPreparo{}, err
	}
	e := n.estadosRodadas[p.Pedido.Altura]
	if e.Mudanca.Pedido != p.Pedido {
		return votoPreparo{}, ErrPropostaRejeitada
	}
	if e.RodadaVoto == p.Pedido.Rodada {
		if e.Candidato == nil || e.Candidato.Hash != p.Bloco.Hash || e.Voto == nil {
			return votoPreparo{}, ErrPropostaRejeitada
		}
		return *e.Voto, nil
	}
	if est := n.cadeia.Estado(); est != nil {
		if err := est.ValidarBloco(p.Bloco); err != nil {
			return votoPreparo{}, err
		}
	}
	v := votoPreparo{Endereco: n.carteira.Endereco, Publica: n.carteira.ChavePublica}
	sig, err := AssinarDados(n.carteira.ChavePrivada, bytesFase("PREPARO", p.Bloco, p.Pedido.Rodada))
	if err != nil {
		return votoPreparo{}, err
	}
	v.Assinatura = sig
	e.Candidato = &p.Bloco
	e.RodadaVoto = p.Pedido.Rodada
	e.Voto = &v
	if err = n.salvarRodada(p.Pedido.Altura, e); err != nil {
		return votoPreparo{}, err
	}
	return v, nil
}
func (n *NoConsenso) confirmarRodada(c certificadoPreparo) (VotoValidador, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.falhaPersistenciaRodadas {
		return VotoValidador{}, ErrPropostaRejeitada
	}
	topo := n.cadeia.UltimoBloco()
	if err := n.validarPreparo(c, topo); err != nil {
		return VotoValidador{}, err
	}
	e := n.estadosRodadas[c.Bloco.Indice]
	if e.Mudanca.Pedido.Rodada != c.Rodada || e.RodadaVoto != c.Rodada || e.Candidato == nil || e.Candidato.Hash != c.Bloco.Hash {
		return VotoValidador{}, ErrPropostaRejeitada
	}
	// O certificado fica persistido antes de emitir a assinatura de confirmação.
	e.Preparado = &c
	if err := n.salvarRodada(c.Bloco.Indice, e); err != nil {
		return VotoValidador{}, err
	}
	sig, err := AssinarDados(n.carteira.ChavePrivada, bytesFase("CONFIRMACAO", c.Bloco, c.Rodada))
	if err != nil {
		return VotoValidador{}, err
	}
	return VotoValidador{ValidadorID: n.validadorID, Endereco: n.carteira.Endereco, ChavePublica: n.carteira.ChavePublica, Assinatura: sig}, nil
}
