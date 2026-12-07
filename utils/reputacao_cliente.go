package utils

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"vaiJunto/blockchain"
)

// resolverAlvoEndereco aceita um endereço VJ-... diretamente ou consulta o e-mail no consórcio.
func resolverAlvoEndereco(emailLogado, entrada string, enviar EnviarFunc) (string, bool) {
	entrada = strings.TrimSpace(entrada)
	if entrada == "" || entrada == "0" {
		return "", false
	}
	if strings.HasPrefix(entrada, blockchain.PrefixoEndereco) {
		return entrada, true
	}
	payload, _ := json.Marshal(PayloadConsultarEndereco{Email: entrada})
	resp, ok := enviar(MensagemRequisicao{Acao: AcaoConsultarEndereco, Usuario: emailLogado, Payload: payload})
	if !ok {
		return "", false
	}
	if !resp.Sucesso {
		fmt.Println("\n[ERRO]:", resp.Mensagem)
		return "", false
	}
	var re RespostaEndereco
	if err := json.Unmarshal(resp.Payload, &re); err != nil || re.Endereco == "" {
		fmt.Println("\n[ERRO]: resposta de endereço inválida.")
		return "", false
	}
	fmt.Println("Endereço resolvido:", re.Endereco)
	return re.Endereco, true
}

// MenuReputacao exibe o submenu de reputação pública (avaliação, ausência, denúncia e consulta própria).
// Toda operação é assinada localmente no cliente com a chave privada Ed25519.
func MenuReputacao(email string, carteira *Carteira, enviar EnviarFunc, ler func(string) string) {
	for {
		ExibirIdentidadePublica(carteira)
		fmt.Println("\n------------ REPUTAÇÃO PÚBLICA (BLOCKCHAIN) ------------")
		fmt.Println("1. Avaliar participante de uma viagem concluída")
		fmt.Println("2. Registrar ausência no embarque (no-show)")
		fmt.Println("3. Denunciar usuário de uma viagem")
		fmt.Println("4. Ver minha reputação pública")
		fmt.Println("0. Voltar")
		fmt.Println("--------------------------------------------------------")

		switch ler("Escolha uma opção: ") {
		case "1":
			reservaID := ler("ID da Reserva concluída (0 para voltar): ")
			if reservaID == "" || reservaID == "0" {
				continue
			}
			alvoInput := ler("E-mail ou endereço VJ-... do participante avaliado (0 para voltar): ")
			alvo, ok := resolverAlvoEndereco(email, alvoInput, enviar)
			if !ok {
				continue
			}
			notaStr := ler("Nota (1 a 5): ")
			notaInt, err := strconv.Atoi(strings.TrimSpace(notaStr))
			if err != nil || notaInt < 1 || notaInt > 5 {
				fmt.Println("[ERRO]: informe uma nota inteira entre 1 e 5.")
				continue
			}
			comentario := ler("Comentário (opcional): ")

			v, ok := consultarSaldoCliente(email, enviar)
			if !ok {
				continue
			}
			tx, err := blockchain.NovaTransacaoAvaliar(carteira, blockchain.PayloadAvaliar{
				ReservaID:  reservaID,
				Alvo:       alvo,
				Nota:       uint8(notaInt),
				Comentario: comentario,
			}, v.ProximoNonce, time.Now().Unix())
			if err != nil {
				fmt.Println("\n[ERRO]: falha ao assinar avaliação:", err)
				continue
			}
			raw, _ := json.Marshal(tx)
			if resp, enviou := enviar(MensagemRequisicao{Acao: AcaoAvaliarViagem, Usuario: email, Payload: raw}); enviou {
				imprimirResultado(resp)
			}

		case "2":
			reservaID := ler("ID da Reserva (0 para voltar): ")
			if reservaID == "" || reservaID == "0" {
				continue
			}
			ausenteInput := ler("E-mail ou endereço VJ-... de quem faltou no embarque (0 para voltar): ")
			ausente, ok := resolverAlvoEndereco(email, ausenteInput, enviar)
			if !ok {
				continue
			}
			motivo := ler("Observação/motivo (opcional): ")

			v, ok := consultarSaldoCliente(email, enviar)
			if !ok {
				continue
			}
			tx, err := blockchain.NovaTransacaoRegistrarAusencia(carteira, blockchain.PayloadRegistrarAusencia{
				ReservaID: reservaID,
				Ausente:   ausente,
				Motivo:    motivo,
			}, v.ProximoNonce, time.Now().Unix())
			if err != nil {
				fmt.Println("\n[ERRO]: falha ao assinar registro de ausência:", err)
				continue
			}
			raw, _ := json.Marshal(tx)
			if resp, enviou := enviar(MensagemRequisicao{Acao: AcaoRegistrarAusencia, Usuario: email, Payload: raw}); enviou {
				imprimirResultado(resp)
			}

		case "3":
			reservaID := ler("ID da Reserva (0 para voltar): ")
			if reservaID == "" || reservaID == "0" {
				continue
			}
			acusadoInput := ler("E-mail ou endereço VJ-... do denunciado (0 para voltar): ")
			acusado, ok := resolverAlvoEndereco(email, acusadoInput, enviar)
			if !ok {
				continue
			}
			motivo := ler("Motivo da denúncia (obrigatório): ")
			if strings.TrimSpace(motivo) == "" {
				fmt.Println("[ERRO]: o motivo é obrigatório.")
				continue
			}

			v, ok := consultarSaldoCliente(email, enviar)
			if !ok {
				continue
			}
			tx, err := blockchain.NovaTransacaoDenunciar(carteira, blockchain.PayloadDenunciar{
				ReservaID: reservaID,
				Acusado:   acusado,
				Motivo:    motivo,
			}, v.ProximoNonce, time.Now().Unix())
			if err != nil {
				fmt.Println("\n[ERRO]: falha ao assinar denúncia:", err)
				continue
			}
			raw, _ := json.Marshal(tx)
			if resp, enviou := enviar(MensagemRequisicao{Acao: AcaoDenunciarUsuario, Usuario: email, Payload: raw}); enviou {
				imprimirResultado(resp)
			}

		case "4":
			exibirAuditoriaUsuario(email, carteira.Endereco, enviar)

		case "0":
			return
		default:
			fmt.Println("Opção inválida.")
		}
	}
}

// MenuAuditoria permite auditar qualquer usuário (saldo + reputação + histórico)
// ou qualquer itinerário/reserva diretamente pela cópia local da blockchain.
func MenuAuditoria(email string, carteira *Carteira, enviar EnviarFunc, ler func(string) string) {
	for {
		ExibirIdentidadePublica(carteira)
		fmt.Println("\n------------ AUDITORIA INDEPENDENTE (BLOCKCHAIN) ------------")
		fmt.Println("1. Auditar usuário (saldo, reputação e histórico)")
		fmt.Println("2. Auditar itinerário / reserva (escrow, pagamentos e ocorrências)")
		fmt.Println("0. Voltar")
		fmt.Println("-------------------------------------------------------------")

		switch ler("Escolha uma opção: ") {
		case "1":
			alvo := ler("Endereço VJ-... ou e-mail (vazio = você mesmo, 0 para voltar): ")
			if alvo == "0" {
				continue
			}
			if strings.TrimSpace(alvo) == "" {
				alvo = carteira.Endereco
			}
			exibirAuditoriaUsuario(email, alvo, enviar)

		case "2":
			reservaID := ler("ID da Reserva para auditar (0 para voltar): ")
			if reservaID == "" || reservaID == "0" {
				continue
			}
			exibirAuditoriaItinerario(email, reservaID, enviar)

		case "0":
			return
		default:
			fmt.Println("Opção inválida.")
		}
	}
}

func exibirAuditoriaUsuario(email, alvo string, enviar EnviarFunc) {
	payload, _ := json.Marshal(PayloadAuditarUsuario{Alvo: alvo})
	resp, ok := enviar(MensagemRequisicao{Acao: AcaoAuditarUsuario, Usuario: email, Payload: payload})
	if !ok {
		return
	}
	if !resp.Sucesso {
		fmt.Println("\n[ERRO]:", resp.Mensagem)
		return
	}
	var aud blockchain.AuditoriaUsuario
	if err := json.Unmarshal(resp.Payload, &aud); err != nil {
		fmt.Println("\n[ERRO]: resposta de auditoria inválida.")
		return
	}

	fmt.Println("\n========== AUDITORIA INDEPENDENTE DE USUÁRIO ==========")
	fmt.Printf("Endereço        : %s\n", aud.Endereco)
	fmt.Printf("Saldo Livre     : %d tokens | Saldo Bloqueado (Escrow): %d tokens\n", aud.SaldoLivre, aud.SaldoBloqueado)
	fmt.Printf("Nonce Atual     : %d | Altura da Cadeia: %d blocos\n", aud.NonceAtual, aud.AlturaCadeia)
	fmt.Printf("Raiz do Estado  : %.20s...\n", aud.RaizEstado)
	fmt.Printf("Reputação       : Nota Média %.2f (%d avaliação(ões)) | Ausências: %d | Denúncias: %d | Canc. Tardios: %d | Canc. Motorista: %d\n",
		aud.Reputacao.MediaNotas, aud.Reputacao.TotalAvaliacoes, aud.Reputacao.TotalAusencias,
		aud.Reputacao.TotalDenuncias, aud.Reputacao.TotalCancelamentosTardios, aud.Reputacao.TotalCancelamentosMotorista)

	if len(aud.Reputacao.Avaliacoes) > 0 {
		fmt.Println("\n  Avaliações recebidas:")
		for _, a := range aud.Reputacao.Avaliacoes {
			fmt.Printf("    - Reserva %s | Nota %d/5 | Por: %s | \"%s\"\n", a.ReservaID, a.Nota, a.Autor, a.Comentario)
		}
	}
	if len(aud.Reputacao.Ausencias) > 0 {
		fmt.Println("\n  Ausências no embarque:")
		for _, a := range aud.Reputacao.Ausencias {
			fmt.Printf("    - Reserva %s | Reportado por: %s | Motivo: %s\n", a.ReservaID, a.Autor, a.Motivo)
		}
	}
	if len(aud.Reputacao.Denuncias) > 0 {
		fmt.Println("\n  Denúncias:")
		for _, d := range aud.Reputacao.Denuncias {
			fmt.Printf("    - Reserva %s | Por: %s | Motivo: %s\n", d.ReservaID, d.Autor, d.Motivo)
		}
	}
	if len(aud.Reputacao.Cancelamentos) > 0 {
		fmt.Println("\n  Ocorrências de cancelamento:")
		for _, c := range aud.Reputacao.Cancelamentos {
			fmt.Printf("    - Reserva %s | Tipo: %s | Retido: %d | Devolvido: %d | %s\n",
				c.ReservaID, c.Tipo, c.ValorRetido, c.ValorDevolvido, c.Motivo)
		}
	}
	fmt.Printf("\n  Histórico na Blockchain (%d transação(ões)):\n", len(aud.Historico))
	for _, ev := range aud.Historico {
		fmt.Printf("    - Bloco #%d (%s) | %s | Remetente: %s | Tx: %.14s...\n",
			ev.BlocoIndice, time.Unix(ev.BlocoTimestamp, 0).Format("02/01/2006 15:04"), ev.Tipo, ev.Remetente, ev.TransacaoID)
	}
	fmt.Println("=======================================================")
}

func exibirAuditoriaItinerario(email, reservaID string, enviar EnviarFunc) {
	payload, _ := json.Marshal(PayloadAuditarItinerario{ReservaID: reservaID})
	resp, ok := enviar(MensagemRequisicao{Acao: AcaoAuditarItinerario, Usuario: email, Payload: payload})
	if !ok {
		return
	}
	if !resp.Sucesso {
		fmt.Println("\n[ERRO]:", resp.Mensagem)
		return
	}
	var aud blockchain.AuditoriaItinerario
	if err := json.Unmarshal(resp.Payload, &aud); err != nil {
		fmt.Println("\n[ERRO]: resposta de auditoria inválida.")
		return
	}

	fmt.Println("\n========= AUDITORIA INDEPENDENTE DE ITINERÁRIO =========")
	fmt.Printf("Reserva ID : %s | Cadeia: %d blocos (Topo: %.16s...)\n", aud.ReservaID, aud.AlturaCadeia, aud.HashTopo)
	if aud.Escrow != nil {
		status := "ATIVA (ESCROW BLOQUEADO)"
		if aud.Escrow.Concluido {
			status = "CONCLUÍDA (MOTORISTAS PAGOS)"
		} else if aud.Escrow.Cancelado {
			if aud.Escrow.CanceladoTardio {
				status = fmt.Sprintf("CANCELADA TARDIA (Retido: %d | Devolvido: %d)", aud.Escrow.ValorRetido, aud.Escrow.ValorDevolvido)
			} else {
				status = fmt.Sprintf("CANCELADA (Devolvido: %d)", aud.Escrow.ValorDevolvido)
			}
		}
		fmt.Printf("Passageiro : %s\n", aud.Escrow.Passageiro)
		fmt.Printf("Valor Total: %d tokens | Status: %s\n", aud.Escrow.ValorTotal, status)
		fmt.Println("  Trechos no Escrow:")
		for _, t := range aud.Escrow.Trechos {
			fmt.Printf("    - Trecho %s | Motorista: %s | Valor: %d tokens\n", t.TrechoID, t.Motorista, t.Valor)
		}
	}
	fmt.Printf("\n  Ocorrências: %d avaliação(ões) | %d ausência(s) | %d denúncia(s) | %d cancelamento(s)\n",
		len(aud.Avaliacoes), len(aud.Ausencias), len(aud.Denuncias), len(aud.Cancelamentos))
	fmt.Printf("  Linha do Tempo (%d evento(s) imutável(is)):\n", len(aud.Historico))
	for _, ev := range aud.Historico {
		fmt.Printf("    - Bloco #%d (%s) | %s | Por: %s | Tx: %.14s...\n",
			ev.BlocoIndice, time.Unix(ev.BlocoTimestamp, 0).Format("02/01/2006 15:04"), ev.Tipo, ev.Remetente, ev.TransacaoID)
	}
	fmt.Println("========================================================")
}
