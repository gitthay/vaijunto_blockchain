package utils

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sync"
	"time"
	"vaiJunto/blockchain"
)

const janelaIdentidade = 60 * time.Second

type ProvaIdentidade struct {
	Email        string      `json:"email"`
	Senha        string      `json:"senha"`
	Tipo         TipoUsuario `json:"tipo"`
	ChavePublica string      `json:"chave_publica"`
}

// Assina a requisição completa, incluindo as credenciais no cadastro/login,
// com um identificador aleatório gerado pelo cliente e horário de emissão.
func dadosOperacao(req MensagemRequisicao) ([]byte, error) {
	req.Assinatura = ""
	return json.Marshal(struct {
		Dominio string             `json:"dominio"`
		Req     MensagemRequisicao `json:"requisicao"`
	}{"VAIJUNTO-OPERACAO-V2", req})
}
func AssinarOperacao(req *MensagemRequisicao, carteira *Carteira) error {
	if carteira == nil {
		return fmt.Errorf("carteira indisponível")
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	req.NonceIdentidade = hex.EncodeToString(b)
	req.TimestampIdentidade = time.Now().Unix()
	dados, err := dadosOperacao(*req)
	if err != nil {
		return err
	}
	req.Assinatura, err = blockchain.AssinarDados(carteira.ChavePrivada, dados)
	return err
}
func ValidarOperacao(chavePublica string, req MensagemRequisicao) bool {
	b, err := hex.DecodeString(req.NonceIdentidade)
	if err != nil || len(b) != 32 || hex.EncodeToString(b) != req.NonceIdentidade {
		return false
	}
	agora := time.Now().Unix()
	janela := int64(janelaIdentidade / time.Second)
	if req.TimestampIdentidade < agora-janela || req.TimestampIdentidade > agora+janela {
		return false
	}
	dados, err := dadosOperacao(req)
	if err != nil {
		return false
	}
	ok, err := blockchain.VerificarAssinatura(chavePublica, dados, req.Assinatura)
	return err == nil && ok
}

var muRequisicoesIdentidade sync.Mutex

// Registra o identificador antes de executar a operação. O registro permanece
// após reiniciar o servidor; falhas de leitura/gravação impedem a operação.
func ConsumirOperacaoAssinada(chavePublica string, req MensagemRequisicao) error {
	if !ValidarOperacao(chavePublica, req) {
		return fmt.Errorf("assinatura inválida ou requisição expirada")
	}
	muRequisicoesIdentidade.Lock()
	defer muRequisicoesIdentidade.Unlock()
	path := ArquivoUsuarios + ".requisicoes.json"
	usados := map[string]int64{}
	if err := lerJSONDuravel(path, &usados); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("registro de requisições indisponível: %w", err)
	}
	if usados == nil {
		return fmt.Errorf("registro de requisições inválido")
	}
	agora := time.Now().Unix()
	janela := int64(janelaIdentidade / time.Second)
	if req.TimestampIdentidade < agora-janela || req.TimestampIdentidade > agora+janela {
		return fmt.Errorf("requisição expirada")
	}
	// Não descarta entradas enquanto a requisição ainda puder ser aceita.
	for k, v := range usados {
		if v < agora-janela {
			delete(usados, k)
		}
	}
	chaveBytes, err := hex.DecodeString(chavePublica)
	if err != nil {
		return err
	}
	k := hex.EncodeToString(chaveBytes) + ":" + req.NonceIdentidade
	if _, ok := usados[k]; ok {
		return fmt.Errorf("requisição já utilizada")
	}
	usados[k] = req.TimestampIdentidade
	return gravarJSONDuravel(path, usados)
}

func AutenticarConexao(conn net.Conn, acao TipoAcao, email, senha string, tipo TipoUsuario, carteira *Carteira) (MensagemResposta, error) {
	return autenticarComPrazo(conn, acao, email, senha, tipo, carteira, 30*time.Second)
}
func autenticarComPrazo(conn net.Conn, acao TipoAcao, email, senha string, tipo TipoUsuario, carteira *Carteira, prazo time.Duration) (MensagemResposta, error) {
	if carteira == nil {
		return MensagemResposta{}, fmt.Errorf("carteira indisponível")
	}
	p := ProvaIdentidade{Email: email, Senha: senha, Tipo: tipo, ChavePublica: carteira.ChavePublica}
	raw, err := json.Marshal(p)
	if err != nil {
		return MensagemResposta{}, err
	}
	return enviarAssinada(conn, MensagemRequisicao{Acao: acao, Usuario: email, Payload: raw}, carteira, prazo)
}
func EnviarOperacaoAssinada(conn net.Conn, req MensagemRequisicao, carteira *Carteira) (MensagemResposta, error) {
	return enviarAssinada(conn, req, carteira, 30*time.Second)
}
func enviarAssinada(conn net.Conn, req MensagemRequisicao, carteira *Carteira, prazo time.Duration) (MensagemResposta, error) {
	var resp MensagemResposta
	if carteira == nil {
		return resp, fmt.Errorf("carteira indisponível")
	}
	ExibirOperacaoPublica(req.Acao, carteira)
	if err := AssinarOperacao(&req, carteira); err != nil {
		return resp, err
	}
	if err := conn.SetDeadline(time.Now().Add(prazo)); err != nil {
		return resp, err
	}
	defer conn.SetDeadline(time.Time{})
	MensagemAviso("Aguardando confirmação do servidor...")
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return resp, fmt.Errorf("falha ao enviar %s; resultado desconhecido: %w", req.Acao, err)
	}
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return resp, fmt.Errorf("sem confirmação de %s; resultado desconhecido. Verifique antes de repetir: %w", req.Acao, err)
	}
	return resp, nil
}

func AutorizarAcaoIdentidade(tipo TipoUsuario, req MensagemRequisicao) bool {
	if tipo != TipoMotorista && tipo != TipoPassageiro {
		return false
	}
	switch req.Acao {
	case AcaoPublicarCarona:
		var c Carona
		return tipo == TipoMotorista && json.Unmarshal(req.Payload, &c) == nil && c.MotoristaID == req.Usuario
	case AcaoConsultarCaronas, AcaoCancelarCarona, AcaoConsultarPassageirosCarona:
		return tipo == TipoMotorista
	case AcaoCotarReserva, AcaoReservarTrecho, AcaoListarReservas:
		return tipo == TipoPassageiro
	default:
		return true
	}
}
