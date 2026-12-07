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

// limparTela limpa a área visível do terminal e reposiciona o cursor.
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

// aguardarEnter mantém o resultado visível antes de retornar ao menu.
func aguardarEnter() {
	fmt.Print("\n" + utils.CinzaClaro + "Pressione Enter para continuar..." + utils.Reset)
	_, _ = leitor.ReadString('\n')
}

func exibirResposta(resp utils.MensagemResposta) {
	if resp.Sucesso {
		utils.MensagemSucesso(resp.Mensagem)
	} else if strings.Contains(resp.Mensagem, "ATENÇÃO") {
		utils.MensagemAviso(resp.Mensagem)
	} else {
		utils.MensagemErro(resp.Mensagem)
	}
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

	// Servidor voltou: reautentica automaticamente a sessão do motorista
	respAuthReconexao, err := utils.AutenticarConexao(novaConn, utils.AcaoAutenticar, email, senha, utils.TipoMotorista, carteira)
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

// função auxiliar para consultar a lista atual de caronas
func buscarCaronas(conexao *net.Conn, serverAddr, email, senha string, carteira *utils.Carteira, buf []byte) ([]utils.Carona, bool) {
	req := utils.MensagemRequisicao{Acao: utils.AcaoConsultarCaronas, Usuario: email}
	resp, ok := enviarRequisicaoTCP(conexao, serverAddr, email, senha, carteira, req, buf)
	if !ok {
		return nil, false
	}

	var caronas []utils.Carona
	_ = json.Unmarshal(resp.Payload, &caronas)
	return caronas, true
}

func buscarPassageirosDaCarona(conexao *net.Conn, serverAddr, email, senha string, carteira *utils.Carteira, caronaID string, buf []byte) ([]string, bool) {
	payload, _ := json.Marshal(map[string]string{"carona_id": caronaID})
	req := utils.MensagemRequisicao{Acao: utils.AcaoConsultarPassageirosCarona, Usuario: email, Payload: payload}
	resp, ok := enviarRequisicaoTCP(conexao, serverAddr, email, senha, carteira, req, buf)
	if !ok {
		return nil, false
	}

	var passageiros []string
	_ = json.Unmarshal(resp.Payload, &passageiros)
	return passageiros, true
}

func exibirCaronas(titulo string, caronas []utils.Carona) {
	utils.ExibirCabecalho(titulo)
	if len(caronas) == 0 {
		utils.MensagemAviso("Nenhuma carona encontrada.")
		return
	}
	larguras := []int{6, 22, 22, 12, 13, 12, 7}
	for i, c := range caronas {
		fmt.Printf("\n[%d] ID: %s | Assentos totais: %d\n", i+1, c.ID, c.AssentosTot)
		utils.TabelaCabecalho([]string{"Trecho", "Origem", "Destino", "Data", "Horário", "Preço", "Livres"}, larguras)
		for idx, t := range c.Trechos {
			livres := "-"
			if c.Ativa {
				livres = strconv.Itoa(t.AssentosLivre)
			}
			utils.TabelaLinha([]string{strconv.Itoa(idx + 1), t.Origem, t.Destino, t.DataPartida.String(), t.HorarioPartida.Format("15:04") + " - " + t.HorarioChegada.Format("15:04"), fmt.Sprintf("T$ %.2f", t.Preco), livres}, larguras)
		}
		utils.TabelaRodape(larguras)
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
		return
	}
	defer func() {
		if conexao != nil {
			_ = conexao.Close()
		}
	}()

	buf := make([]byte, 16384)

	// AUTENTICAÇÃO
	var email, senha string
	var carteira *utils.Carteira
	for {
		limparTela(nil)
		utils.ExibirCabecalho("VAIJUNTO - MOTORISTA")
		utils.ExibirCabecalho("Acesso")
		fmt.Println("1. Entrar\n2. Criar conta\n0. Sair")
		utils.LinhaDivisoria()
		opcao := lerTexto("Escolha: ")
		if opcao == "0" {
			return
		}
		if opcao != "1" && opcao != "2" {
			continue
		}
		email = lerTexto("Digite seu Email: ")
		senha = lerTexto("Digite sua Senha: ")
		if email == "" || senha == "" {
			utils.MensagemAviso("Informe e-mail e senha.")
			aguardarEnter()
			continue
		}
		acao := utils.AcaoAutenticar
		var errCarteira error
		if opcao == "2" {
			if senha != lerTexto("Confirme sua Senha: ") {
				utils.MensagemAviso("Senhas diferentes.")
				aguardarEnter()
				continue
			}
			acao = utils.AcaoCadastrar
			carteira, errCarteira = utils.PrepararCarteiraCadastro(email)
		} else {
			carteira, errCarteira = utils.CarregarCarteiraExistente(email)
		}
		if errCarteira != nil {
			utils.MensagemErro(fmt.Sprintf("Carteira local indisponível: %v. No login, restaure a carteira original; nenhuma chave será criada.", errCarteira))
			aguardarEnter()
			continue
		}
		utils.ExibirIdentidadePublica(carteira)
		if opcao == "1" {
			publica := lerTexto("Digite sua chave pública: ")
			if !strings.EqualFold(strings.TrimSpace(publica), carteira.ChavePublica) {
				utils.MensagemErro("Chave pública não corresponde à carteira local.")
				aguardarEnter()
				continue
			}
		}
		resp, err := utils.AutenticarConexao(conexao, acao, email, senha, utils.TipoMotorista, carteira)
		if err != nil {
			utils.MensagemErro(err.Error())
			return
		}

		if !resp.Sucesso {
			utils.MensagemErro(resp.Mensagem)
			aguardarEnter()
			continue
		}
		utils.MensagemSucesso(resp.Mensagem)
		aguardarEnter()
		break
	}

	//MENU PRINCIPAL
	primeiraExibicao := true
	for {
		if !primeiraExibicao {
			aguardarEnter()
		}
		primeiraExibicao = false
		limparTela(carteira)
		utils.ExibirCabecalho("Menu principal")
		fmt.Println("1. Publicar Nova Carona")
		fmt.Println("2. Listar Minhas Caronas")
		fmt.Println("3. Consultar Passageiros de uma Carona")
		fmt.Println("4. Cancelar Carona")
		fmt.Println("5. Carteira de Tokens")
		fmt.Println("6. Reputação (Avaliar / Ausência / Denunciar)")
		fmt.Println("7. Auditoria Independente (Usuário / Itinerário)")
		fmt.Println("8. Cancelar Reserva em Escrow (Devolução Integral)")
		fmt.Println("0. Sair")
		utils.LinhaDivisoria()

		opcao := lerTexto("Escolha uma opção: ")

		limparTela(carteira)
		switch opcao {
		case "1":
			utils.ExibirCabecalho("Publicar carona")
			utils.MensagemAviso("Digite 0 em qualquer campo para voltar.")

			// Leitura e validação da quantidade de assentos
			var assentos int
			cancelarCadastro := false
			for {
				assentosStr := lerTexto("Quantidade total de assentos do veículo: ")
				if assentosStr == "0" {
					cancelarCadastro = true
					break
				}
				val, err := strconv.Atoi(assentosStr)
				if err != nil || val <= 0 {
					utils.MensagemErro("Quantidade de assentos inválida. Tente novamente.")
					continue
				}
				assentos = val
				break
			}
			if cancelarCadastro {
				continue
			}

			// Leitura e validação da data da viagem
			var dataViagem utils.Data
			var dia, mes, ano int
			for {
				dataStr := lerTexto("Data da viagem (DD/MM/AAAA): ")
				if dataStr == "0" {
					cancelarCadastro = true
					break
				}
				partesData := strings.Split(dataStr, "/")
				if len(partesData) != 3 {
					utils.MensagemErro("Formato inválido. Use DD/MM/AAAA (ex: 15/10/2026). Tente novamente.")
					continue
				}
				d, errDia := strconv.Atoi(partesData[0])
				m, errMes := strconv.Atoi(partesData[1])
				a, errAno := strconv.Atoi(partesData[2])
				if errDia != nil || errMes != nil || errAno != nil || d < 1 || d > 31 || m < 1 || m > 12 || a < 2024 {
					utils.MensagemErro("Data inválida ou valores incorretos. Tente novamente.")
					continue
				}
				dia, mes, ano = d, m, a
				dataViagem = utils.NovaData(dia, mes, ano)
				break
			}
			if cancelarCadastro {
				continue
			}

			var trechos []utils.Trecho
			var ultimaCidadeDestino string
			var ultimoHorarioChegada time.Time

			for {
				numeroTrecho := len(trechos) + 1
				utils.ExibirCabecalho(fmt.Sprintf("Trecho %d", numeroTrecho))

				// Origem
				var origem string
				if numeroTrecho == 1 {
					for {
						origem = lerTexto("Cidade de Origem: ")
						if origem == "0" {
							cancelarCadastro = true
							break
						}
						if strings.TrimSpace(origem) == "" {
							utils.MensagemErro("Origem não pode ser vazia. Tente novamente.")
							continue
						}
						break
					}
				} else {
					origem = ultimaCidadeDestino
					fmt.Printf("Cidade de Origem: %s (automática)\n", origem)
				}
				if cancelarCadastro {
					break
				}

				// Destino
				var destino string
				for {
					destino = lerTexto("Cidade de Destino: ")
					if destino == "0" {
						cancelarCadastro = true
						break
					}
					if strings.TrimSpace(destino) == "" {
						utils.MensagemErro("Destino não pode ser vazio. Tente novamente.")
						continue
					}
					if strings.EqualFold(origem, destino) {
						utils.MensagemErro("A cidade de destino não pode ser igual à de origem. Tente novamente.")
						continue
					}
					break
				}
				if cancelarCadastro {
					break
				}

				// Horário de Partida
				var horarioPartida time.Time
				if numeroTrecho == 1 {
					for {
						horaPartidaStr := lerTexto("Horário de Partida (HH:MM): ")
						if horaPartidaStr == "0" {
							cancelarCadastro = true
							break
						}

						parsedHora, err := time.Parse("15:04", horaPartidaStr)
						if err != nil {
							utils.MensagemErro("Formato de horário inválido. Use HH:MM (ex: 08:30). Tente novamente.")
							continue
						}

						horarioPartida = time.Date(ano, time.Month(mes), dia, parsedHora.Hour(), parsedHora.Minute(), 0, 0, time.Local)
						break
					}
				} else {
					// Automaticamente igual à chegada do trecho anterior
					horarioPartida = ultimoHorarioChegada
					fmt.Printf("Horário de Partida: %s (automático do trecho anterior)\n", horarioPartida.Format("15:04"))
				}
				if cancelarCadastro {
					break
				}

				// Horário de Chegada
				var horarioChegada time.Time
				for {
					horaChegadaStr := lerTexto("Horário de Chegada (HH:MM): ")
					if horaChegadaStr == "0" {
						cancelarCadastro = true
						break
					}

					parsedHora, err := time.Parse("15:04", horaChegadaStr)
					if err != nil {
						utils.MensagemErro("Formato de horário inválido. Use HH:MM (ex: 10:00). Tente novamente.")
						continue
					}

					horarioChegada = time.Date(ano, time.Month(mes), dia, parsedHora.Hour(), parsedHora.Minute(), 0, 0, time.Local)

					if !horarioChegada.After(horarioPartida) {
						utils.MensagemErro(fmt.Sprintf("Equívoco no horário! A chegada (%s) deve ser após a partida (%s). Tente novamente.",
							horarioChegada.Format("15:04"), horarioPartida.Format("15:04")))
						continue
					}
					break
				}
				if cancelarCadastro {
					break
				}

				// Preço
				var preco float64
				for {
					precoStr := lerTexto("Preço deste trecho (T$): ")
					if precoStr == "0" {
						cancelarCadastro = true
						break
					}

					p, err := strconv.ParseFloat(strings.ReplaceAll(precoStr, ",", "."), 64)
					if err != nil || p <= 0 || p >= 1<<53 || p != float64(uint64(p)) {
						utils.MensagemErro("Preço inválido. Digite uma quantidade inteira positiva de tokens. Tente novamente.")
						continue
					}
					preco = p
					break
				}
				if cancelarCadastro {
					break
				}

				// Registra o trecho
				trechos = append(trechos, utils.Trecho{
					Origem:         origem,
					Destino:        destino,
					DataPartida:    dataViagem,
					HorarioPartida: horarioPartida,
					HorarioChegada: horarioChegada,
					Preco:          preco,
					AssentosLivre:  assentos,
				})

				ultimaCidadeDestino = destino
				ultimoHorarioChegada = horarioChegada

				maisTrecho := lerTexto("Deseja adicionar mais um trecho a esta carona? (s/n): ")
				if strings.ToLower(maisTrecho) != "s" {
					break
				}
			}

			if cancelarCadastro || len(trechos) == 0 {
				utils.MensagemAviso("Publicação cancelada.")
				continue
			}

			novaCarona := utils.Carona{
				ID:          fmt.Sprintf("CAR-%d", time.Now().UnixNano()),
				MotoristaID: email,
				AssentosTot: assentos,
				Ativa:       true,
				Trechos:     trechos,
			}

			payload, _ := json.Marshal(novaCarona)
			req := utils.MensagemRequisicao{Acao: utils.AcaoPublicarCarona, Usuario: email, Payload: payload}
			resp, ok := enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, req, buf)
			if !ok {
				continue
			}
			exibirResposta(resp)

		case "2":
			caronas, ok := buscarCaronas(&conexao, *serverAddr, email, senha, carteira, buf)
			if !ok {
				continue
			}
			utils.ExibirCabecalho("MINHAS CARONAS")

			if len(caronas) == 0 {
				utils.MensagemAviso("Nenhuma carona encontrada.")
				continue
			}

			var ativas []utils.Carona
			var naoAtivas []utils.Carona

			for _, c := range caronas {
				if c.Ativa {
					ativas = append(ativas, c)
				} else {
					naoAtivas = append(naoAtivas, c)
				}
			}

			exibirCaronas("Caronas ativas", ativas)
			exibirCaronas("Caronas canceladas", naoAtivas)

		case "3":
			caronas, ok := buscarCaronas(&conexao, *serverAddr, email, senha, carteira, buf)
			if !ok {
				continue
			}
			utils.ExibirCabecalho("CONSULTAR PASSAGEIROS DA CARONA")

			if len(caronas) == 0 {
				utils.MensagemAviso("Nenhuma carona encontrada.")
				continue
			}

			for i, c := range caronas {
				origemGeral := c.Trechos[0].Origem
				destinoGeral := c.Trechos[len(c.Trechos)-1].Destino
				status := "Ativa"
				if !c.Ativa {
					status = "Cancelada"
				}
				fmt.Printf("[%d] ID: %s | Rota: %s -> %s (%s)\n", i+1, c.ID, origemGeral, destinoGeral, status)
			}

			fmt.Println("\n[0] Voltar ao menu")
			input := lerTexto("Escolha o número da carona para ver os passageiros: ")
			num, err := strconv.Atoi(input)
			if err != nil || num == 0 || num > len(caronas) {
				continue
			}

			caronaEscolhida := caronas[num-1]
			passageiros, ok := buscarPassageirosDaCarona(&conexao, *serverAddr, email, senha, carteira, caronaEscolhida.ID, buf)
			if !ok {
				continue
			}

			utils.ExibirCabecalho(fmt.Sprintf("Passageiros da carona %s", caronaEscolhida.ID))
			if len(passageiros) == 0 {
				utils.MensagemAviso("Nenhum passageiro reservou esta carona ainda.")
			} else {
				larguras := []int{5, 48}
				utils.TabelaCabecalho([]string{"Nº", "Passageiro"}, larguras)
				for i, p := range passageiros {
					utils.TabelaLinha([]string{strconv.Itoa(i + 1), p}, larguras)
				}
				utils.TabelaRodape(larguras)
			}

		case "4":
			caronas, ok := buscarCaronas(&conexao, *serverAddr, email, senha, carteira, buf)
			if !ok {
				continue
			}
			utils.ExibirCabecalho("CANCELAR CARONA")

			if len(caronas) == 0 {
				utils.MensagemAviso("Nenhuma carona encontrada.")
				continue
			}

			// Filtra apenas as ativas
			var ativasParaCancelar []utils.Carona
			for _, c := range caronas {
				if c.Ativa {
					ativasParaCancelar = append(ativasParaCancelar, c)
				}
			}

			if len(ativasParaCancelar) == 0 {
				utils.MensagemAviso("Não há caronas ativas disponíveis para cancelamento.")
				continue
			}

			// Exibe detalhes completos de cada carona ativa
			abortouPorQueda := false
			for i, c := range ativasParaCancelar {
				origemGeral := "Indefinida"
				destinoGeral := "Indefinido"
				dataStr := "Indefinida"
				if len(c.Trechos) > 0 {
					origemGeral = c.Trechos[0].Origem
					destinoGeral = c.Trechos[len(c.Trechos)-1].Destino
					dataStr = c.Trechos[0].DataPartida.String()
				}

				passageiros, okP := buscarPassageirosDaCarona(&conexao, *serverAddr, email, senha, carteira, c.ID, buf)
				if !okP {
					abortouPorQueda = true
					break
				}

				fmt.Printf("\n[%d] Rota: %s -> %s | Data: %s | Trechos: %d\n",
					i+1, origemGeral, destinoGeral, dataStr, len(c.Trechos))

				if len(passageiros) == 0 {
					fmt.Println("    Passageiros: Nenhum passageiro reservou esta carona.")
				} else {
					fmt.Printf("    Passageiros (%d): %s\n", len(passageiros), strings.Join(passageiros, ", "))
				}
			}
			if abortouPorQueda {
				continue
			}

			fmt.Println("\n[0] Voltar ao menu")

			input := lerTexto("Escolha o número da carona para cancelar: ")
			num, err := strconv.Atoi(input)
			if err != nil || num == 0 || num > len(ativasParaCancelar) {
				continue
			}

			caronaEscolhida := ativasParaCancelar[num-1]
			payload, _ := json.Marshal(map[string]interface{}{"carona_id": caronaEscolhida.ID, "confirmar": false})
			req := utils.MensagemRequisicao{Acao: utils.AcaoCancelarCarona, Usuario: email, Payload: payload}
			resp, ok := enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, req, buf)
			if !ok {
				continue
			}

			exibirResposta(resp)

			if !resp.Sucesso && strings.Contains(resp.Mensagem, "ATENÇÃO") {
				confirmar := lerTexto("Deseja realmente cancelar? (s/n ou 0 para voltar): ")
				if strings.ToLower(confirmar) == "s" {
					payloadConf, _ := json.Marshal(map[string]interface{}{"carona_id": caronaEscolhida.ID, "confirmar": true})
					req.Payload = payloadConf
					resp, ok = enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, req, buf)
					if !ok {
						continue
					}
					exibirResposta(resp)
				}
			}

		case "5":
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
		case "8":
			utils.ExibirCabecalho("CANCELAR RESERVA EM ESCROW (MOTORISTA)")
			enviarFn := func(r utils.MensagemRequisicao) (utils.MensagemResposta, bool) {
				return enviarRequisicaoTCP(&conexao, *serverAddr, email, senha, carteira, r, buf)
			}
			cat, ok := utils.ConsultarCatalogoLedger(email, enviarFn)
			if !ok {
				continue
			}
			var ativas []utils.EscrowCatalogo
			for _, e := range cat.Escrows {
				if e.SouMotorista && !e.Concluido && !e.Cancelado {
					ativas = append(ativas, e)
				}
			}
			if len(ativas) == 0 {
				utils.MensagemAviso("Você não possui reservas ativas em escrow para cancelar.")
				continue
			}
			for i, e := range ativas {
				extra := ""
				if e.HorarioPartida > 0 {
					extra = " | Partida: " + time.Unix(e.HorarioPartida, 0).Format("02/01/2006 15:04")
				}
				fmt.Printf("[%d] %s | Valor: %d tokens%s\n", i+1, e.ReservaID, e.ValorTotal, extra)
			}
			fmt.Println("\n[0] Voltar ao menu")
			var escolha int
			voltar := false
			for {
				entrada := lerTexto("Escolha o número da reserva para cancelar (0 para voltar): ")
				if entrada == "" || entrada == "0" {
					voltar = true
					break
				}
				n, err := strconv.Atoi(entrada)
				if err != nil || n < 1 || n > len(ativas) {
					utils.MensagemErro(fmt.Sprintf("Informe um número entre 1 e %d (ou 0 para voltar).", len(ativas)))
					continue
				}
				escolha = n - 1
				break
			}
			if voltar {
				continue
			}
			if strings.ToLower(lerTexto("Confirmar cancelamento com devolução integral ao passageiro? (s/n): ")) != "s" {
				continue
			}
			respSaldo, ok := enviarFn(utils.MensagemRequisicao{Acao: utils.AcaoSaldoTokens, Usuario: email})
			if !ok || !respSaldo.Sucesso {
				utils.MensagemErro(respSaldo.Mensagem)
				continue
			}
			var saldo utils.RespostaSaldo
			if json.Unmarshal(respSaldo.Payload, &saldo) != nil {
				continue
			}
			tx, err := blockchain.NovaTransacaoCancelarEscrow(carteira, ativas[escolha].ReservaID, saldo.ProximoNonce, time.Now().Unix())
			if err != nil {
				utils.MensagemErro(err.Error())
				continue
			}
			rawTx, _ := json.Marshal(tx)
			if respCanc, ok := enviarFn(utils.MensagemRequisicao{Acao: utils.AcaoCancelarReserva, Usuario: email, Payload: rawTx}); ok {
				exibirResposta(respCanc)
			}
		case "0":
			utils.MensagemAviso("Saindo...")
			return
		default:
			utils.MensagemAviso("Opção inválida.")
		}
	}
}
