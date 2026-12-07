package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"vaiJunto/blockchain"
	"vaiJunto/utils"
)

var leitor = bufio.NewReader(os.Stdin)

// limparTela limpa o terminal e o histórico em terminais compatíveis.
func limparTela(carteira *utils.Carteira) {
	cmd := exec.Command("clear")
	cmd.Stdout = os.Stdout
	if cmd.Run() != nil {
		fmt.Print("\033[H\033[2J")
	}
	// Limpa também o histórico visível em terminais compatíveis.
	fmt.Print("\033[3J\033[H")
	utils.ExibirIdentidadePublica(carteira)
}

// aguardarEnter mantém os resultados visíveis antes de voltar ao menu.
func aguardarEnter() bool {
	fmt.Print("\n" + utils.CinzaClaro + "Pressione Enter para continuar..." + utils.Reset)
	_, err := leitor.ReadString('\n')
	return err == nil
}

func lerTexto(rotulo string) string {
	fmt.Print(rotulo)
	texto, _ := leitor.ReadString('\n')
	// Remove a quebra de linha (\n ou \r\n) e espaços extras antes e depois
	return strings.TrimSpace(texto)
}

// enviarRequisicaoTCP envia uma requisição ao servidor e detecta quedas de conexão (EOF / reset).
// Se o servidor tiver caído, avisa claramente ao usuário e tenta reconectar automaticamente
// caso o servidor já tenha voltado ao ar.
func enviarRequisicaoTCP(conexao *net.Conn, serverAddr, email, senha string, carteira *utils.Carteira, req utils.MensagemRequisicao, buf []byte) (utils.MensagemResposta, bool) {
	if *conexao != nil {
		resp, err := utils.EnviarOperacaoAssinada(*conexao, req, carteira)
		if err == nil {
			return resp, true
		}

		_ = (*conexao).Close()
		*conexao = nil
	}

	utils.MensagemAviso(fmt.Sprintf("A conexão com o servidor (%s) foi perdida! Tentando reconectar...", serverAddr))

	novaConn, errDial := net.DialTimeout("tcp", serverAddr, 2*time.Second)
	if errDial != nil {
		utils.MensagemErro(fmt.Sprintf("O servidor (%s) caiu e continua fora do ar no momento. Aguarde ele voltar e tente novamente.", serverAddr))
		return utils.MensagemResposta{}, false
	}

	// Servidor voltou: reautentica automaticamente a sessão do passageiro
	respAuthReconexao, err := utils.AutenticarConexao(novaConn, utils.AcaoAutenticar, email, senha, utils.TipoPassageiro, carteira)
	if err != nil {
		novaConn.Close()
		return utils.MensagemResposta{}, false
	}

	if !respAuthReconexao.Sucesso {
		_ = novaConn.Close()
		utils.MensagemErro(respAuthReconexao.Mensagem)
		return utils.MensagemResposta{}, false
	}
	// Não reenvia automaticamente: a operação anterior pode ter sido confirmada
	// antes da perda da resposta (especialmente recargas e publicação de caronas).

	*conexao = novaConn
	utils.MensagemSucesso(fmt.Sprintf("Conexão restabelecida automaticamente com o servidor (%s)!", serverAddr))

	utils.MensagemAviso("Consulte o estado da operação anterior antes de tentar novamente.")
	return utils.MensagemResposta{}, false
}

// função auxiliar para consultar as reservas do cliente
func buscarReservas(conexao *net.Conn, serverAddr, email, senha string, carteira *utils.Carteira, buf []byte) ([]utils.Reserva, bool) {
	req := utils.MensagemRequisicao{Acao: utils.AcaoListarReservas, Usuario: email}
	resp, ok := enviarRequisicaoTCP(conexao, serverAddr, email, senha, carteira, req, buf)
	if !ok {
		return nil, false
	}

	var reservas []utils.Reserva
	_ = json.Unmarshal(resp.Payload, &reservas)
	return reservas, true
}

// exibirDetalhesReserva imprime a reserva e cada um de seus trechos, indicando se algum servidor participante está offline
func exibirDetalhesReserva(indice int, r utils.Reserva) {
	origemGeral := "[Servidor Offline]"
	destinoGeral := "[Servidor Offline]"
	dataHoraStr := "Consultando servidor..."

	if len(r.Itinerario) > 0 {
		if r.Itinerario[0].Origem != "" {
			origemGeral = r.Itinerario[0].Origem
		}
		if r.Itinerario[len(r.Itinerario)-1].Destino != "" {
			destinoGeral = r.Itinerario[len(r.Itinerario)-1].Destino
		}
		if !r.Itinerario[0].HorarioPartida.IsZero() && !r.Itinerario[0].ServidorOffline {
			dataHoraStr = fmt.Sprintf("%s às %s",
				r.Itinerario[0].HorarioPartida.Format("02/01/2006"),
				r.Itinerario[0].HorarioPartida.Format("15:04"))
		} else if r.Itinerario[0].ServidorOffline {
			dataHoraStr = "[Servidor do 1º trecho OFFLINE]"
		}
	}

	utils.ExibirCabecalho(fmt.Sprintf("Reserva %d", indice))
	fmt.Printf("ID Reserva: %s\nRota: %s -> %s\n", r.ID, origemGeral, destinoGeral)
	if r.Status != "" {
		fmt.Println("    Status:", r.Status)
	}
	fmt.Printf("    Partida: %s | Valor Total: T$ %.2f | Trechos: %d\n", dataHoraStr, r.ValorTotal, len(r.Itinerario))

	for j, t := range r.Itinerario {
		emp := t.EmpresaID
		if emp == "" {
			emp = "local"
		}
		if t.ServidorOffline {
			fmt.Printf("      Trecho %d [%s]: (Carona ID: %s | Servidor: %s) -> [SERVIDOR OFFLINE - Detalhes indisponíveis no momento]\n",
				j+1, emp, t.CaronaID, t.ServidorURL)
		} else {
			fmt.Printf("      Trecho %d [%s]: %s -> %s (Carona ID: %s | Motorista: %s | Partida: %s | Chegada: %s | T$ %.2f)\n",
				j+1, emp, t.Origem, t.Destino, t.CaronaID, t.MotoristaID,
				t.HorarioPartida.Format("15:04"), t.HorarioChegada.Format("15:04"), t.Preco)
		}
	}
}

func exibirResposta(resp utils.MensagemResposta) {
	if resp.Sucesso {
		utils.MensagemSucesso(resp.Mensagem)
	} else {
		utils.MensagemErro(resp.Mensagem)
	}
}

func main() {
	// Flag para aceitar IP dinâmico na execução do terminal
	serverAddr := flag.String("server", "localhost:8081", "Endereço do servidor TCP (ex: 192.168.1.15:8081)")
	flag.Parse()

	// Conecta ao endereço configurado
	conexao, err := net.Dial("tcp", *serverAddr)
	if err != nil {
		utils.MensagemErro(fmt.Sprintf("Erro ao conectar ao servidor: %v", err))
		os.Exit(1)
	}
	defer func() {
		if conexao != nil {
			_ = conexao.Close()
		}
	}()

	buf := make([]byte, 16384)

	//AUTENTICAÇÃO
	var email, senha string
	var carteira *utils.Carteira
	for {
		limparTela(nil)
		utils.ExibirCabecalho("VAIJUNTO - PASSAGEIRO")
		utils.ExibirCabecalho("Autenticação")
		fmt.Println("1. Entrar\n2. Criar conta\n0. Sair")
		utils.LinhaDivisoria()
		opcao := lerTexto("Escolha: ")
		if opcao == "0" {
			return
		}
		if opcao != "1" && opcao != "2" {
			if !aguardarEnter() {
				return
			}
			continue
		}
		email = lerTexto("Digite seu Email: ")
		senha = lerTexto("Digite sua Senha: ")
		if email == "" || senha == "" {
			utils.MensagemErro("Informe e-mail e senha.")
			if !aguardarEnter() {
				return
			}
			continue
		}
		acao := utils.AcaoAutenticar
		var errCarteira error
		if opcao == "2" {
			if senha != lerTexto("Confirme sua Senha: ") {
				utils.MensagemErro("Senhas diferentes.")
				if !aguardarEnter() {
					return
				}
				continue
			}
			acao = utils.AcaoCadastrar
			carteira, errCarteira = utils.PrepararCarteiraCadastro(email)
		} else {
			carteira, errCarteira = utils.CarregarCarteiraExistente(email)
		}
		if errCarteira != nil {
			utils.MensagemErro(fmt.Sprintf("Carteira local indisponível: %v. No login, restaure a carteira original; nenhuma chave será criada.", errCarteira))
			if !aguardarEnter() {
				return
			}
			continue
		}
		utils.ExibirIdentidadePublica(carteira)
		if opcao == "1" {
			publica := lerTexto("Digite sua chave pública: ")
			if !strings.EqualFold(strings.TrimSpace(publica), carteira.ChavePublica) {
				utils.MensagemErro("Chave pública não corresponde à carteira local.")
				if !aguardarEnter() {
					return
				}
				continue
			}
		}
		resp, err := utils.AutenticarConexao(conexao, acao, email, senha, utils.TipoPassageiro, carteira)
		if err != nil {
			utils.MensagemErro(err.Error())
			return
		}

		if !resp.Sucesso {
			utils.MensagemErro(resp.Mensagem)
			if !aguardarEnter() {
				return
			}
			continue
		}
		utils.MensagemSucesso(resp.Mensagem)
		if !aguardarEnter() {
			return
		}
		break
	}

	// MENU PRINCIPAL
	primeiraExibicao := true
	for {
		if !primeiraExibicao && !aguardarEnter() {
			return
		}
		primeiraExibicao = false
		limparTela(carteira)
		utils.ExibirCabecalho("Menu principal")
		fmt.Println("1. Buscar/Reservar Caronas")
		fmt.Println("2. Minhas Reservas")
		fmt.Println("3. Cancelar Reserva")
		fmt.Println("4. Carteira de Tokens")
		fmt.Println("5. Concluir viagem")
		fmt.Println("6. Reputação (Avaliar / Ausência / Denunciar)")
		fmt.Println("7. Auditoria Independente (Usuário / Itinerário)")
		fmt.Println("0. Sair")
		utils.LinhaDivisoria()

		opcao := lerTexto("Escolha uma opção: ")

		limparTela(carteira)
		switch opcao {
		case "1":
			utils.ExibirCabecalho("Buscar itinerários")
			utils.MensagemAviso("Digite 0 em qualquer campo para voltar.")
			origem := lerTexto("Origem: ")
			if origem == "0" {
				continue
			}

			destino := lerTexto("Destino: ")
			if destino == "0" {
				continue
			}

			// Leitura e validação da data
			var dataFiltro utils.Data
			cancelarBusca := false
			for {
				dataStr := lerTexto("Data da viagem (DD/MM/AAAA): ")
				if dataStr == "0" {
					cancelarBusca = true
					break
				}
				partes := strings.Split(dataStr, "/")
				if len(partes) != 3 {
					utils.MensagemErro("Formato inválido. Use DD/MM/AAAA. Tente novamente.")
					continue
				}
				d, errD := strconv.Atoi(partes[0])
				m, errM := strconv.Atoi(partes[1])
				a, errA := strconv.Atoi(partes[2])
				if errD != nil || errM != nil || errA != nil || d < 1 || d > 31 || m < 1 || m > 12 {
					utils.MensagemErro("Data inválida. Tente novamente.")
					continue
				}
				dataFiltro = utils.NovaData(d, m, a)
				break
			}
			if cancelarBusca {
				continue
			}

			filtro := struct {
				Origem  string     `json:"origem"`
				Destino string     `json:"destino"`
				Data    utils.Data `json:"data"`
			}{
				Origem:  origem,
				Destino: destino,
				Data:    dataFiltro,
			}

			payload, _ := json.Marshal(filtro)
			req := utils.MensagemRequisicao{Acao: utils.AcaoBuscarItinerario, Usuario: email, Payload: payload}
			resp, ok := enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, req, buf)
			if !ok {
				continue
			}

			var itinerariosEncontrados []utils.Itinerario
			_ = json.Unmarshal(resp.Payload, &itinerariosEncontrados)

			utils.ExibirCabecalho("Resultados da busca")
			fmt.Println(resp.Mensagem)

			if len(itinerariosEncontrados) == 0 {
				utils.MensagemAviso("Nenhum itinerário encontrado para a rota e data especificadas.")
				continue
			}

			for i, itin := range itinerariosEncontrados {
				utils.ExibirCabecalho(fmt.Sprintf("Opção %d", i+1))
				fmt.Printf("Preço total: T$ %.2f\n", itin.PrecoTotal)
				for j, t := range itin.Trechos {
					emp := t.EmpresaID
					if emp == "" {
						emp = "local"
					}
					fmt.Printf("  Trecho %d [%s]: %s -> %s | Partida: %s | Chegada: %s (Carona ID: %s | Motorista: %s)\n",
						j+1, emp, t.Origem, t.Destino, t.HorarioPartida.Format("15:04"), t.HorarioChegada.Format("15:04"), t.CaronaID, t.MotoristaID)
				}
			}

			// Pergunta se deseja reservar ou voltar (repete se digitar algo inválido)
			utils.LinhaDivisoria()
			var desejaReservar string
			for {
				desejaReservar = strings.ToLower(lerTexto("Deseja reservar algum desses itinerários? (s/n): "))
				if desejaReservar == "s" || desejaReservar == "n" {
					break
				}
				utils.MensagemErro("Digite apenas 's' para sim ou 'n' para não.")
			}

			if desejaReservar == "n" {
				continue
			}

			input := lerTexto("Digite o número da OPÇÃO desejada (ou 0 para cancelar): ")
			num, err := strconv.Atoi(input)
			if err != nil || num <= 0 || num > len(itinerariosEncontrados) {
				utils.MensagemAviso("Reserva não realizada.")
				continue
			}

			itinerarioEscolhido := itinerariosEncontrados[num-1]
			rawCotacao, _ := json.Marshal(itinerarioEscolhido)
			cot, ok := enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, utils.MensagemRequisicao{Acao: utils.AcaoCotarReserva, Usuario: email, Payload: rawCotacao}, buf)
			if !ok {
				continue
			}
			if !cot.Sucesso {
				utils.MensagemErro(cot.Mensagem)
				continue
			}
			var c utils.CotacaoReserva
			if json.Unmarshal(cot.Payload, &c) != nil {
				utils.MensagemErro("Cotação inválida")
				continue
			}
			utils.ExibirCabecalho("Cotação da reserva")
			larguras := []int{24, 22}
			utils.TabelaCabecalho([]string{"Descrição", "Tokens"}, larguras)
			utils.TabelaLinha([]string{"Saldo disponível", fmt.Sprint(c.Saldo)}, larguras)
			utils.TabelaLinha([]string{"Valor a bloquear", fmt.Sprint(c.Escrow.ValorTotal)}, larguras)
			utils.TabelaRodape(larguras)
			if strings.ToLower(lerTexto("Confirmar bloqueio de tokens? (s/n): ")) != "s" {
				continue
			}
			tx, err := blockchain.NovaTransacaoCriarEscrow(carteira, c.Escrow, c.Nonce, time.Now().Unix())
			if err != nil {
				utils.MensagemErro(err.Error())
				continue
			}
			payloadReserva, _ := json.Marshal(utils.ReservaComTokens{Itinerario: c.Itinerario, Transacao: tx})

			reqReserva := utils.MensagemRequisicao{Acao: utils.AcaoReservarTrecho, Usuario: email, Payload: payloadReserva}
			respReserva, ok := enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, reqReserva, buf)
			if !ok {
				continue
			}

			exibirResposta(respReserva)

		case "2":
			reservas, ok := buscarReservas(&conexao, *serverAddr, email, senha, carteira, buf)
			if !ok {
				continue
			}
			utils.ExibirCabecalho("Minhas reservas")
			fmt.Println("Consulta em tempo real ao consórcio.")
			if len(reservas) == 0 {
				utils.MensagemAviso("Você não possui reservas ativas.")
				continue
			}
			for i, r := range reservas {
				exibirDetalhesReserva(i+1, r)
			}

		case "3", "5":
			if opcao == "3" {
				utils.ExibirCabecalho("Cancelar reserva")
			} else {
				utils.ExibirCabecalho("Concluir viagem")
			}
			reservas, ok := buscarReservas(&conexao, *serverAddr, email, senha, carteira, buf)
			if !ok {
				continue
			}
			// Inclui também eventuais escrows ativos na blockchain ainda não sincronizados localmente
			vistos := make(map[string]bool, len(reservas))
			for _, r := range reservas {
				vistos[r.ID] = true
			}
			if cat, okCat := utils.ConsultarCatalogoLedger(email, func(r utils.MensagemRequisicao) (utils.MensagemResposta, bool) {
				return enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, r, buf)
			}); okCat {
				for _, e := range cat.Escrows {
					if e.SouPassageiro && !e.Concluido && !e.Cancelado && !vistos[e.ReservaID] {
						reservas = append(reservas, utils.Reserva{
							ID:         e.ReservaID,
							ValorTotal: float64(e.ValorTotal),
							Status:     "ESCROW PENDENTE NA BLOCKCHAIN",
						})
						vistos[e.ReservaID] = true
					}
				}
			}
			if len(reservas) == 0 {
				utils.MensagemAviso("Você não possui reservas ativas.")
				continue
			}
			for i, r := range reservas {
				exibirDetalhesReserva(i+1, r)
			}
			fmt.Println("\n[0] Voltar ao menu")
			var num int
			cancelarEscolha := false
			for {
				entrada := lerTexto("Escolha o número da reserva (0 para voltar): ")
				if entrada == "" || entrada == "0" {
					cancelarEscolha = true
					break
				}
				n, err := strconv.Atoi(entrada)
				if err != nil || n < 1 || n > len(reservas) {
					utils.MensagemErro(fmt.Sprintf("Informe um número entre 1 e %d (ou 0 para voltar).", len(reservas)))
					continue
				}
				num = n
				break
			}
			if cancelarEscolha {
				continue
			}
			id := reservas[num-1].ID
			if strings.ToLower(lerTexto("Confirma a operação? (s/n): ")) != "s" {
				continue
			}
			if opcao == "5" && strings.ToLower(lerTexto("Confirma que chegou ao destino final? (s/n): ")) != "s" {
				continue
			}
			resp, ok := enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, utils.MensagemRequisicao{Acao: utils.AcaoSaldoTokens, Usuario: email}, buf)
			if !ok || !resp.Sucesso {
				utils.MensagemErro(resp.Mensagem)
				continue
			}
			var saldo utils.RespostaSaldo
			if json.Unmarshal(resp.Payload, &saldo) != nil {
				continue
			}
			var tx blockchain.Transacao
			var err error
			acao := utils.AcaoCancelarReserva
			if opcao == "5" {
				acao = utils.AcaoConcluirViagem
				tx, err = blockchain.NovaTransacaoConcluirViagem(carteira, id, saldo.ProximoNonce, time.Now().Unix())
			} else {
				tx, err = blockchain.NovaTransacaoCancelarEscrow(carteira, id, saldo.ProximoNonce, time.Now().Unix())
			}
			if err != nil {
				utils.MensagemErro(err.Error())
				continue
			}
			payload, _ := json.Marshal(tx)
			resp, ok = enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, utils.MensagemRequisicao{Acao: acao, Usuario: email, Payload: payload}, buf)
			if ok {
				exibirResposta(resp)
			}

		case "4":
			utils.MenuTokens(email, carteira, func(r utils.MensagemRequisicao) (utils.MensagemResposta, bool) {
				return enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, r, buf)
			}, lerTexto)
		case "6":
			utils.MenuReputacao(email, carteira, func(r utils.MensagemRequisicao) (utils.MensagemResposta, bool) {
				return enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, r, buf)
			}, lerTexto)
		case "7":
			utils.MenuAuditoria(email, carteira, func(r utils.MensagemRequisicao) (utils.MensagemResposta, bool) {
				return enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, r, buf)
			}, lerTexto)
		case "0":
			fmt.Println(utils.CinzaClaro + "Saindo..." + utils.Reset)
			return
		default:
			utils.MensagemAviso("Opção inválida.")
		}
	}
}
