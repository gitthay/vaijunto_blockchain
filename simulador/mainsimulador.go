package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"vaiJunto/blockchain"
	"vaiJunto/utils"
)

type clienteTCP struct {
	addr     string
	email    string
	senha    string
	tipo     utils.TipoUsuario
	carteira *blockchain.Carteira
	conn     net.Conn
	dec      *json.Decoder
	enc      *json.Encoder
}

func conectarECadastrar(addr, email, senha string, tipo utils.TipoUsuario) (*clienteTCP, error) {
	conn, err := net.DialTimeout("tcp", addr, 4*time.Second)
	if err != nil {
		return nil, fmt.Errorf("falha ao conectar em %s: %w", addr, err)
	}
	cart, err := blockchain.GerarCarteira()
	if err != nil {
		conn.Close()
		return nil, err
	}
	c := &clienteTCP{
		addr:     addr,
		email:    email,
		senha:    senha,
		tipo:     tipo,
		carteira: cart,
		conn:     conn,
		dec:      json.NewDecoder(conn),
		enc:      json.NewEncoder(conn),
	}

	resp, err := c.enviar(utils.AcaoCadastrar, map[string]interface{}{
		"email":         email,
		"senha":         senha,
		"tipo":          tipo,
		"chave_publica": cart.ChavePublica,
	})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !resp.Sucesso {
		conn.Close()
		return nil, fmt.Errorf("cadastro de %s em %s falhou: %s", email, addr, resp.Mensagem)
	}
	return c, nil
}

func (c *clienteTCP) fechar() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *clienteTCP) enviar(acao utils.TipoAcao, payload interface{}) (utils.MensagemResposta, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return utils.MensagemResposta{}, err
		}
		raw = b
	}
	if err := c.enc.Encode(utils.MensagemRequisicao{
		Acao:    acao,
		Usuario: c.email,
		Payload: raw,
	}); err != nil {
		return utils.MensagemResposta{}, err
	}
	var resp utils.MensagemResposta
	if err := c.dec.Decode(&resp); err != nil {
		return utils.MensagemResposta{}, err
	}
	return resp, nil
}

func (c *clienteTCP) saldo() (utils.RespostaSaldo, error) {
	resp, err := c.enviar(utils.AcaoSaldoTokens, nil)
	if err != nil {
		return utils.RespostaSaldo{}, err
	}
	if !resp.Sucesso {
		return utils.RespostaSaldo{}, fmt.Errorf(resp.Mensagem)
	}
	var s utils.RespostaSaldo
	if err := json.Unmarshal(resp.Payload, &s); err != nil {
		return utils.RespostaSaldo{}, err
	}
	return s, nil
}

func getJSON(endpoint string, destino interface{}) error {
	cli := &http.Client{Timeout: 4 * time.Second}
	resp, err := cli.Get(endpoint)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d em %s", resp.StatusCode, endpoint)
	}
	return json.NewDecoder(resp.Body).Decode(destino)
}

func dividirCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func main() {
	tcpFlag := flag.String("tcp", "localhost:8081,localhost:8082,localhost:8083,localhost:8084", "Endereços TCP das 4 empresas (A,B,C,D)")
	httpFlag := flag.String("http", "http://localhost:9081,http://localhost:9082,http://localhost:9083,http://localhost:9084", "URLs HTTP REST das 4 empresas (A,B,C,D)")
	flag.Parse()

	tcps := dividirCSV(*tcpFlag)
	https := dividirCSV(*httpFlag)
	if len(tcps) < 4 || len(https) < 4 {
		log.Fatalf("Informe os 4 endereços TCP e 4 URLs HTTP (empresaA..empresaD). Recebido tcp=%d http=%d", len(tcps), len(https))
	}

	sufixo := fmt.Sprintf("%d", time.Now().Unix()%100000)

	fmt.Println("=======================================================================")
	fmt.Println("  SIMULADOR REAL END-TO-END — CONSÓRCIO VAIJUNTO COM BLOCKCHAIN (4 NÓS)")
	fmt.Println("=======================================================================")

	// -------------------------------------------------------------------------
	// FASE 1: Identidade Criptográfica, Bloco Gênesis e Quórum BFT nas 4 Empresas
	// -------------------------------------------------------------------------
	fmt.Println("\n[FASE 1] Verificando identidade criptográfica e consenso nos 4 contêineres...")
	var identidades []blockchain.IdentidadeNo
	for i, base := range https {
		var id blockchain.IdentidadeNo
		if err := getJSON(base+"/api/blockchain/identidade", &id); err != nil {
			log.Fatalf("[FALHA] Contêiner %d (%s) inacessível: %v\nCertifique-se de rodar 'docker compose up --build -d' antes.", i+1, base, err)
		}
		identidades = append(identidades, id)
		fmt.Printf("  - %-10s | Endereço: %s | Altura: %d | Quórum BFT: %d | Topo: %.16s...\n",
			id.ValidadorID, id.Endereco, id.Altura, id.QuorumMinimo, id.HashTopo)
	}
	for i := 1; i < len(identidades); i++ {
		if identidades[i].HashTopo != identidades[0].HashTopo {
			log.Fatalf("[FALHA] Divergência de topo inicial entre %s e %s", identidades[0].ValidadorID, identidades[i].ValidadorID)
		}
	}
	fmt.Println("  [OK] Todos os 4 contêineres convergem no mesmo topo da blockchain.")

	// -------------------------------------------------------------------------
	// FASE 2: Cadastro de Motoristas (A, B, C), Passageiros (D) e Recarga de Tokens
	// -------------------------------------------------------------------------
	fmt.Println("\n[FASE 2] Cadastrando usuários reais via TCP com carteiras Ed25519 e recarregando tokens...")
	motA, err := conectarECadastrar(tcps[0], "sim_motA_"+sufixo+"@empA.com", "123", utils.TipoMotorista)
	if err != nil {
		log.Fatal(err)
	}
	defer motA.fechar()

	motB, err := conectarECadastrar(tcps[1], "sim_motB_"+sufixo+"@empB.com", "123", utils.TipoMotorista)
	if err != nil {
		log.Fatal(err)
	}
	defer motB.fechar()

	motC, err := conectarECadastrar(tcps[2], "sim_motC_"+sufixo+"@empC.com", "123", utils.TipoMotorista)
	if err != nil {
		log.Fatal(err)
	}
	defer motC.fechar()

	passD, err := conectarECadastrar(tcps[3], "sim_passD_"+sufixo+"@empD.com", "123", utils.TipoPassageiro)
	if err != nil {
		log.Fatal(err)
	}
	defer passD.fechar()

	estranhoD, err := conectarECadastrar(tcps[3], "sim_estranho_"+sufixo+"@empD.com", "123", utils.TipoPassageiro)
	if err != nil {
		log.Fatal(err)
	}
	defer estranhoD.fechar()

	respRec, err := passD.enviar(utils.AcaoRecarregarTokens, utils.PayloadRecarga{Valor: 500})
	if err != nil || !respRec.Sucesso {
		log.Fatalf("[FALHA] Recarga de tokens para passageiro na empresaD: err=%v resp=%+v", err, respRec)
	}
	fmt.Printf("  [OK] Passageiro %s (%s) recarregado: %s\n", passD.email, passD.carteira.Endereco, respRec.Mensagem)

	// -------------------------------------------------------------------------
	// FASE 3: Viagem Multi-Empresa (A + B + C), BFS pela D, 2PC + Escrow BFT
	// -------------------------------------------------------------------------
	fmt.Println("\n[FASE 3] Publicando caronas nas empresas A, B e C, buscando via BFS na D e reservando com 2PC + Escrow...")
	agora := time.Now()
	chegadaPassada := agora.Add(-10 * time.Minute)
	dataPassada := utils.NovaData(chegadaPassada.Day(), int(chegadaPassada.Month()), chegadaPassada.Year())

	publicar := func(cli *clienteTCP, id, orig, dest string, data utils.Data, hPart, hCheg time.Time, preco float64) {
		resp, err := cli.enviar(utils.AcaoPublicarCarona, utils.Carona{
			ID:          id,
			MotoristaID: cli.email,
			AssentosTot: 3,
			Ativa:       true,
			Trechos: []utils.Trecho{{
				Origem:         orig,
				Destino:        dest,
				DataPartida:    data,
				HorarioPartida: hPart,
				HorarioChegada: hCheg,
				Preco:          preco,
				AssentosLivre:  3,
			}},
		})
		if err != nil || !resp.Sucesso {
			log.Fatalf("[FALHA] Publicação de carona %s: err=%v resp=%+v", id, err, resp)
		}
	}

	c1, c2, c3 := "Origem_"+sufixo, "Meio1_"+sufixo, "Meio2_"+sufixo
	c4 := "Destino_"+sufixo
	publicar(motA, "CAR-SIM-A-"+sufixo, c1, c2, dataPassada, chegadaPassada.Add(-30*time.Minute), chegadaPassada.Add(-20*time.Minute), 40)
	publicar(motB, "CAR-SIM-B-"+sufixo, c2, c3, dataPassada, chegadaPassada.Add(-20*time.Minute), chegadaPassada.Add(-10*time.Minute), 60)
	publicar(motC, "CAR-SIM-C-"+sufixo, c3, c4, dataPassada, chegadaPassada.Add(-10*time.Minute), chegadaPassada, 80)

	respBusca, err := passD.enviar(utils.AcaoBuscarItinerario, map[string]interface{}{
		"origem":  c1,
		"destino": c4,
		"data":    dataPassada,
	})
	if err != nil || !respBusca.Sucesso {
		log.Fatalf("[FALHA] Busca federada BFS: err=%v resp=%+v", err, respBusca)
	}
	var itins []utils.Itinerario
	_ = json.Unmarshal(respBusca.Payload, &itins)
	if len(itins) == 0 || len(itins[0].Trechos) != 3 {
		log.Fatalf("[FALHA] Esperava itinerário com 3 trechos (A+B+C), obtido %d itinerário(s)", len(itins))
	}
	fmt.Printf("  [OK] BFS na empresaD encontrou rota combinando 3 empresas (Preço Total: T$ %.0f).\n", itins[0].PrecoTotal)

	respCot, err := passD.enviar(utils.AcaoCotarReserva, itins[0])
	if err != nil || !respCot.Sucesso {
		log.Fatalf("[FALHA] Cotação de reserva: err=%v resp=%+v", err, respCot)
	}
	var cot utils.CotacaoReserva
	_ = json.Unmarshal(respCot.Payload, &cot)

	txEscrow, err := blockchain.NovaTransacaoCriarEscrow(passD.carteira, cot.Escrow, cot.Nonce, time.Now().Unix())
	if err != nil {
		log.Fatal(err)
	}
	respRes, err := passD.enviar(utils.AcaoReservarTrecho, utils.ReservaComTokens{
		Itinerario: cot.Itinerario,
		Transacao:  txEscrow,
	})
	if err != nil || !respRes.Sucesso {
		log.Fatalf("[FALHA] Reserva 2PC + Escrow: err=%v resp=%+v", err, respRes)
	}
	var reservaConcluivel utils.Reserva
	_ = json.Unmarshal(respRes.Payload, &reservaConcluivel)
	fmt.Printf("  [OK] Reserva %s confirmada via 2PC + Escrow BFT (180 tokens bloqueados).\n", reservaConcluivel.ID)

	// -------------------------------------------------------------------------
	// FASE 4: Conclusão da Viagem (Split Atômico) + Reputação + Bloqueio de Fraude
	// -------------------------------------------------------------------------
	fmt.Println("\n[FASE 4] Concluindo viagem (split atômico para 3 motoristas) e testando reputação/antifraude...")
	sPass, _ := passD.saldo()
	txConc, _ := blockchain.NovaTransacaoConcluirViagem(passD.carteira, reservaConcluivel.ID, sPass.ProximoNonce, time.Now().Unix())
	respConc, err := passD.enviar(utils.AcaoConcluirViagem, txConc)
	if err != nil || !respConc.Sucesso {
		log.Fatalf("[FALHA] Conclusão da viagem: err=%v resp=%+v", err, respConc)
	}
	fmt.Printf("  [OK] Viagem %s concluída: %s\n", reservaConcluivel.ID, respConc.Mensagem)

	// Antifraude 1: estranho que não viajou tenta avaliar motA
	txAvFake, _ := blockchain.NovaTransacaoAvaliar(estranhoD.carteira, blockchain.PayloadAvaliar{
		ReservaID: reservaConcluivel.ID, Alvo: motA.carteira.Endereco, Nota: 1, Comentario: "fraude",
	}, 1, time.Now().Unix())
	respAvFake, _ := estranhoD.enviar(utils.AcaoAvaliarViagem, txAvFake)
	if respAvFake.Sucesso {
		log.Fatal("[FALHA] Avaliação falsa de estranho deveria ter sido rejeitada!")
	}
	fmt.Printf("  [OK] Antifraude bloqueou avaliação falsa: %s\n", respAvFake.Mensagem)

	// Antifraude 2: tentativa de gastar acima do saldo
	sPass, _ = passD.saldo()
	txEstouro, _ := blockchain.NovaTransacaoTransferencia(passD.carteira, motA.carteira.Endereco, 9999, sPass.ProximoNonce, time.Now().Unix())
	respEstouro, _ := passD.enviar(utils.AcaoTransferirTokens, txEstouro)
	if respEstouro.Sucesso {
		log.Fatal("[FALHA] Transferência acima do saldo deveria ter sido rejeitada!")
	}
	fmt.Printf("  [OK] Máquina de estados bloqueou gasto acima do saldo: %s\n", respEstouro.Mensagem)

	// Avaliações legítimas + denúncia pelo passageiro real
	sPass, _ = passD.saldo()
	txAvA, _ := blockchain.NovaTransacaoAvaliar(passD.carteira, blockchain.PayloadAvaliar{
		ReservaID: reservaConcluivel.ID, Alvo: motA.carteira.Endereco, Nota: 5, Comentario: "excelente trecho A",
	}, sPass.ProximoNonce, time.Now().Unix())
	respAvA, err := passD.enviar(utils.AcaoAvaliarViagem, txAvA)
	if err != nil || !respAvA.Sucesso {
		log.Fatalf("[FALHA] Avaliação legítima falhou: err=%v resp=%+v", err, respAvA)
	}

	sPass, _ = passD.saldo()
	txDenC, _ := blockchain.NovaTransacaoDenunciar(passD.carteira, blockchain.PayloadDenunciar{
		ReservaID: reservaConcluivel.ID, Acusado: motC.carteira.Endereco, Motivo: "atraso sem aviso",
	}, sPass.ProximoNonce, time.Now().Unix())
	respDenC, err := passD.enviar(utils.AcaoDenunciarUsuario, txDenC)
	if err != nil || !respDenC.Sucesso {
		log.Fatalf("[FALHA] Denúncia legítima falhou: err=%v resp=%+v", err, respDenC)
	}
	fmt.Println("  [OK] Avaliação (nota 5 para motA) e denúncia (contra motC) gravadas permanentemente na rede.")

	// -------------------------------------------------------------------------
	// FASE 5: Cancelamento Tardio Executado pela Própria Rede (30% / 70% + Ocorrência)
	// -------------------------------------------------------------------------
	fmt.Println("\n[FASE 5] Testando regra de cancelamento tardio (< 24h) aplicada pela própria rede...")
	partidaTardia := agora.Add(2 * time.Hour)
	dataTardia := utils.NovaData(partidaTardia.Day(), int(partidaTardia.Month()), partidaTardia.Year())
	oTardio, dTardio := "TardioOrig_"+sufixo, "TardioDest_"+sufixo
	publicar(motB, "CAR-TARDIO-"+sufixo, oTardio, dTardio, dataTardia, partidaTardia, partidaTardia.Add(2*time.Hour), 100)

	itTardio := utils.Itinerario{
		Trechos: []utils.ArestaTrecho{{
			CaronaID:    "CAR-TARDIO-" + sufixo,
			Origem:      oTardio,
			Destino:     dTardio,
			ServidorURL: https[1],
		}},
	}
	respBuscaT, _ := passD.enviar(utils.AcaoBuscarItinerario, map[string]interface{}{
		"origem":  oTardio,
		"destino": dTardio,
		"data":    dataTardia,
	})
	var itinsT []utils.Itinerario
	_ = json.Unmarshal(respBuscaT.Payload, &itinsT)
	if len(itinsT) > 0 {
		itTardio = itinsT[0]
	}

	respCotT, err := passD.enviar(utils.AcaoCotarReserva, itTardio)
	if err != nil || !respCotT.Sucesso {
		log.Fatalf("[FALHA] Cotação de reserva tardia: err=%v resp=%+v", err, respCotT)
	}
	var cotT utils.CotacaoReserva
	_ = json.Unmarshal(respCotT.Payload, &cotT)

	txEscT, _ := blockchain.NovaTransacaoCriarEscrow(passD.carteira, cotT.Escrow, cotT.Nonce, time.Now().Unix())
	respResT, err := passD.enviar(utils.AcaoReservarTrecho, utils.ReservaComTokens{Itinerario: cotT.Itinerario, Transacao: txEscT})
	if err != nil || !respResT.Sucesso {
		log.Fatalf("[FALHA] Reserva tardia falhou: err=%v resp=%+v", err, respResT)
	}
	var reservaTardia utils.Reserva
	_ = json.Unmarshal(respResT.Payload, &reservaTardia)

	sPass, _ = passD.saldo()
	txCancT, _ := blockchain.NovaTransacaoCancelarEscrow(passD.carteira, reservaTardia.ID, sPass.ProximoNonce, time.Now().Unix())
	respCancT, err := passD.enviar(utils.AcaoCancelarReserva, txCancT)
	if err != nil || !respCancT.Sucesso {
		log.Fatalf("[FALHA] Cancelamento tardio falhou: err=%v resp=%+v", err, respCancT)
	}
	fmt.Printf("  [OK] Cancelamento tardio da reserva %s aplicado pela rede (30 tokens retidos para motB, 70 devolvidos ao passD).\n", reservaTardia.ID)

	// -------------------------------------------------------------------------
	// FASE 6: Auditoria Independente e Convergência nos 4 Contêineres Docker
	// -------------------------------------------------------------------------
	fmt.Println("\n[FASE 6] Auditando estado, saldos, reputação e itinerários nos 4 contêineres...")
	var raizEsperada string
	var alturaEsperada int
	for i, base := range https {
		var snap blockchain.SnapshotEstado
		if err := getJSON(base+"/api/blockchain/estado", &snap); err != nil {
			log.Fatalf("[FALHA] Auditoria de estado em %s: %v", base, err)
		}
		if i == 0 {
			raizEsperada = snap.RaizEstado
			alturaEsperada = snap.Altura
		} else if snap.RaizEstado != raizEsperada || snap.Altura != alturaEsperada {
			log.Fatalf("[FALHA] Divergência entre contêineres! %s tem altura=%d raiz=%s (esperado %d / %s)",
				base, snap.Altura, snap.RaizEstado, alturaEsperada, raizEsperada)
		}

		if snap.Saldos[passD.carteira.Endereco] != 290 ||
			snap.Saldos[motA.carteira.Endereco] != 40 ||
			snap.Saldos[motB.carteira.Endereco] != 90 ||
			snap.Saldos[motC.carteira.Endereco] != 80 {
			log.Fatalf("[FALHA] Saldos divergentes em %s: passD=%d motA=%d motB=%d motC=%d",
				base,
				snap.Saldos[passD.carteira.Endereco],
				snap.Saldos[motA.carteira.Endereco],
				snap.Saldos[motB.carteira.Endereco],
				snap.Saldos[motC.carteira.Endereco])
		}
		fmt.Printf("  - Nó %d (%s) | Altura: %d | Raiz: %.20s... | Saldos: passD=290, motA=40, motB=90, motC=80\n",
			i+1, base, snap.Altura, snap.RaizEstado)
	}

	var audIt blockchain.AuditoriaItinerario
	if err := getJSON(https[0]+"/api/blockchain/auditoria/itinerario?reserva_id="+url.QueryEscape(reservaConcluivel.ID), &audIt); err != nil {
		log.Fatalf("[FALHA] Auditoria de itinerário: %v", err)
	}
	var audPass blockchain.AuditoriaUsuario
	if err := getJSON(https[2]+"/api/blockchain/auditoria/usuario?endereco="+url.QueryEscape(passD.carteira.Endereco), &audPass); err != nil {
		log.Fatalf("[FALHA] Auditoria de usuário: %v", err)
	}
	if audPass.Reputacao.TotalCancelamentosTardios != 1 {
		log.Fatalf("[FALHA] Esperava 1 ocorrência de cancelamento tardio na auditoria de passD, obteve %d", audPass.Reputacao.TotalCancelamentosTardios)
	}

	fmt.Printf("  [OK] Auditoria independente confirmada: Itinerário %s (%d eventos, %d avaliação, %d denúncia) | Cancelamentos tardios de passD: %d.\n",
		audIt.ReservaID, len(audIt.Historico), len(audIt.Avaliacoes), len(audIt.Denuncias), audPass.Reputacao.TotalCancelamentosTardios)

	fmt.Println("\n=======================================================================")
	fmt.Println("  SIMULAÇÃO REAL CONCLUÍDA COM 100% DE SUCESSO NOS 4 CONTÊINERES!")
	fmt.Println("=======================================================================")
}
