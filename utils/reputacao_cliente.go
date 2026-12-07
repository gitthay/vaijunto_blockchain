package utils

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"vaiJunto/blockchain"
)

// ConsultarCatalogoLedger busca na blockchain local (e best-effort nos peers)
// os escrows/reservas e usuários conhecidos para seleção por índice nos menus.
func ConsultarCatalogoLedger(email string, enviar EnviarFunc) (CatalogoLedger, bool) {
	resp, ok := enviar(MensagemRequisicao{Acao: AcaoListarCatalogoLedger, Usuario: email})
	if !ok {
		return CatalogoLedger{}, false
	}
	if !resp.Sucesso {
		fmt.Println("\n[ERRO]:", resp.Mensagem)
		return CatalogoLedger{}, false
	}
	var cat CatalogoLedger
	if err := json.Unmarshal(resp.Payload, &cat); err != nil {
		fmt.Println("\n[ERRO]: resposta do catálogo inválida.")
		return CatalogoLedger{}, false
	}
	return cat, true
}

func formatarParticipanteCatalogo(p ParticipanteCatalogo, meuEndereco string) string {
	endCurto := p.Endereco
	if len(endCurto) > 18 {
		endCurto = endCurto[:18] + "..."
	}
	ident := endCurto
	if p.Email != "" {
		ident = fmt.Sprintf("%s (%s)", p.Email, endCurto)
	}
	if p.Papel != "" {
		ident = fmt.Sprintf("%s: %s", p.Papel, ident)
	}
	if meuEndereco != "" && p.Endereco == meuEndereco {
		ident += " [Você]"
	}
	return ident
}

func selecionarIndiceMenu(total int, rotulo string, ler func(string) string) (int, bool) {
	for {
		entrada := strings.TrimSpace(ler(rotulo))
		if entrada == "" || entrada == "0" {
			return -1, false
		}
		num, err := strconv.Atoi(entrada)
		if err != nil || num < 1 || num > total {
			fmt.Printf("[ERRO]: informe um número entre 1 e %d (ou 0 para voltar).\n", total)
			continue
		}
		return num - 1, true
	}
}

func imprimirLinhaEscrowCatalogo(indice int, e EscrowCatalogo) {
	extra := ""
	if e.HorarioPartida > 0 {
		extra = " | Partida: " + time.Unix(e.HorarioPartida, 0).Format("02/01/2006 15:04")
	}
	fmt.Printf("[%d] %s | Status: %s | Valor: %d tokens%s\n", indice, e.ReservaID, e.Status, e.ValorTotal, extra)
}

func selecionarEscrowEParticipante(cat CatalogoLedger, filtro func(EscrowCatalogo) bool, msgVazio string, ler func(string) string) (string, string, bool) {
	var elegiveis []EscrowCatalogo
	for _, e := range cat.Escrows {
		if filtro(e) {
			elegiveis = append(elegiveis, e)
		}
	}
	if len(elegiveis) == 0 {
		fmt.Println("\n[AVISO]:", msgVazio)
		return "", "", false
	}

	fmt.Println("\nViagens disponíveis:")
	for i, e := range elegiveis {
		imprimirLinhaEscrowCatalogo(i+1, e)
	}
	fmt.Println("[0] Voltar")
	idxEscrow, ok := selecionarIndiceMenu(len(elegiveis), "Escolha o número da viagem (0 para voltar): ", ler)
	if !ok {
		return "", "", false
	}
	escolhido := elegiveis[idxEscrow]

	var alvos []ParticipanteCatalogo
	for _, p := range escolhido.Participantes {
		if p.Endereco != cat.MeuEndereco {
			alvos = append(alvos, p)
		}
	}
	if len(alvos) == 0 {
		fmt.Println("\n[AVISO]: nenhum outro participante encontrado nesta viagem.")
		return "", "", false
	}

	fmt.Println("\nParticipantes desta viagem:")
	for i, p := range alvos {
		fmt.Printf("[%d] %s\n", i+1, formatarParticipanteCatalogo(p, cat.MeuEndereco))
	}
	fmt.Println("[0] Voltar")
	idxAlvo, ok := selecionarIndiceMenu(len(alvos), "Escolha o número do participante (0 para voltar): ", ler)
	if !ok {
		return "", "", false
	}
	return escolhido.ReservaID, alvos[idxAlvo].Endereco, true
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
			cat, ok := ConsultarCatalogoLedger(email, enviar)
			if !ok {
				continue
			}
			reservaID, alvo, ok := selecionarEscrowEParticipante(cat, func(e EscrowCatalogo) bool {
				return e.EuParticipo && e.Concluido
			}, "Você ainda não possui viagens concluídas para avaliar.", ler)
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
			cat, ok := ConsultarCatalogoLedger(email, enviar)
			if !ok {
				continue
			}
			reservaID, ausente, ok := selecionarEscrowEParticipante(cat, func(e EscrowCatalogo) bool {
				return e.EuParticipo && !e.Cancelado
			}, "Você não possui viagens elegíveis para registrar ausência.", ler)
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
			cat, ok := ConsultarCatalogoLedger(email, enviar)
			if !ok {
				continue
			}
			reservaID, acusado, ok := selecionarEscrowEParticipante(cat, func(e EscrowCatalogo) bool {
				return e.EuParticipo
			}, "Você não possui viagens registradas para denunciar.", ler)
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
			cat, ok := ConsultarCatalogoLedger(email, enviar)
			if !ok {
				continue
			}
			if len(cat.Usuarios) == 0 {
				fmt.Println("\n[AVISO]: nenhum usuário encontrado na blockchain.")
				continue
			}
			fmt.Println("\nUsuários disponíveis para auditoria:")
			for i, u := range cat.Usuarios {
				fmt.Printf("[%d] %s\n", i+1, formatarParticipanteCatalogo(u, cat.MeuEndereco))
			}
			fmt.Println("[0] Voltar")
			idx, ok := selecionarIndiceMenu(len(cat.Usuarios), "Escolha o número do usuário (0 para voltar): ", ler)
			if !ok {
				continue
			}
			exibirAuditoriaUsuario(email, cat.Usuarios[idx].Endereco, enviar)

		case "2":
			cat, ok := ConsultarCatalogoLedger(email, enviar)
			if !ok {
				continue
			}
			if len(cat.Escrows) == 0 {
				fmt.Println("\n[AVISO]: nenhuma reserva/itinerário registrado na blockchain ainda.")
				continue
			}
			fmt.Println("\nReservas / itinerários registrados na blockchain:")
			for i, e := range cat.Escrows {
				imprimirLinhaEscrowCatalogo(i+1, e)
			}
			fmt.Println("[0] Voltar")
			idx, ok := selecionarIndiceMenu(len(cat.Escrows), "Escolha o número da reserva (0 para voltar): ", ler)
			if !ok {
				continue
			}
			exibirAuditoriaItinerario(email, cat.Escrows[idx].ReservaID, enviar)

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
