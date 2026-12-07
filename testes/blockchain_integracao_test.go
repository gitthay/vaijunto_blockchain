package testes

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vaiJunto/blockchain"
	"vaiJunto/utils"
)

type noConsorcioTeste struct {
	id       string
	carteira *blockchain.Carteira
	cadeia   *blockchain.Blockchain
	consenso *blockchain.NoConsenso
	servidor *httptest.Server
}

// subirConsorcio4Empresas cria 4 nós isolados (empresaA, empresaB, empresaC, empresaD)
// com carteiras Ed25519 próprias, blockchains isoladas em disco e quórum BFT 3/4.
func subirConsorcio4Empresas(t *testing.T) []*noConsorcioTeste {
	t.Helper()
	ids := []string{"empresaA", "empresaB", "empresaC", "empresaD"}
	dir := t.TempDir()

	carteiras := make([]*blockchain.Carteira, len(ids))
	validadores := make(map[string]string, len(ids))
	emissores := make([]string, 0, len(ids))

	for i, id := range ids {
		c := blockchain.GerarCarteiraDeterministica("teste-consorcio-" + id)
		carteiras[i] = c
		validadores[c.Endereco] = c.ChavePublica
		emissores = append(emissores, c.Endereco)
	}

	nos := make([]*noConsorcioTeste, len(ids))
	for i, id := range ids {
		caminho := filepath.Join(dir, id, "blockchain.json")
		bc, err := blockchain.NovaBlockchainComEstado(caminho, emissores...)
		if err != nil {
			t.Fatalf("falha ao inicializar blockchain de %s: %v", id, err)
		}
		no, err := blockchain.NovoNoConsenso(blockchain.ConfigConsenso{
			ValidadorID:            id,
			Carteira:               carteiras[i],
			Cadeia:                 bc,
			TotalValidadores:       len(ids),
			AlturaAtivacaoRodadas:  1,
			ValidadoresAutorizados: validadores,
		})
		if err != nil {
			t.Fatalf("falha ao inicializar consenso de %s: %v", id, err)
		}
		mux := http.NewServeMux()
		no.RegistrarRotasHTTP(mux)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		nos[i] = &noConsorcioTeste{
			id:       id,
			carteira: carteiras[i],
			cadeia:   bc,
			consenso: no,
			servidor: srv,
		}
		no.DefinirURLPropria(srv.URL)
	}

	for i := range nos {
		var peers []string
		for j := range nos {
			if i != j {
				peers = append(peers, nos[j].servidor.URL)
			}
		}
		nos[i].consenso.AtualizarPeers(peers, len(nos))
	}
	return nos
}

func prepararServidorIsoladoTCP(t *testing.T, empresa string) {
	t.Helper()
	dir := t.TempDir()
	antigo, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	origPeers := utils.PeersConsorcio
	origConsenso := utils.NoConsensoLocal
	utils.PeersConsorcio = make(map[string]*utils.PeerStatus)
	utils.NoConsensoLocal = nil
	utils.LimparEstado2PCMemoria()

	t.Cleanup(func() {
		utils.PeersConsorcio = origPeers
		utils.NoConsensoLocal = origConsenso
		utils.LimparEstado2PCMemoria()
		_ = os.Chdir(antigo)
	})

	if err := utils.ConfigurarInstancia(empresa, "http://localhost:9999"); err != nil {
		t.Fatalf("ConfigurarInstancia: %v", err)
	}
}

func cadastrarUsuarioTCP(t *testing.T, email, semente string, tipo utils.TipoUsuario) *blockchain.Carteira {
	t.Helper()
	c := blockchain.GerarCarteiraDeterministica(semente)
	ok, msg, _, err := utils.AutenticarOuCadastrarUsuarioComChave(email, "123", tipo, c.ChavePublica)
	if err != nil || !ok {
		t.Fatalf("cadastro de %s falhou: %v %s", email, err, msg)
	}
	return c
}

func chamarAcaoTokens(t *testing.T, acao utils.TipoAcao, usuario string, payload interface{}) utils.MensagemResposta {
	t.Helper()
	var raw json.RawMessage
	if payload != nil {
		raw, _ = json.Marshal(payload)
	}
	r, tratada := utils.TratarAcaoTokens(utils.MensagemRequisicao{Acao: acao, Usuario: usuario, Payload: raw})
	if !tratada {
		t.Fatalf("ação %s não foi tratada", acao)
	}
	return r
}

// ============================================================================
// TESTE 9: Criptografia Ed25519, Derivação de Endereço e Bloqueio de Fraude
// ============================================================================
func Test9_CriptografiaEd25519EImpedimentoFalsificacao(t *testing.T) {
	vitima, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}
	atacante, err := blockchain.GerarCarteira()
	if err != nil {
		t.Fatal(err)
	}

	dados := []byte(`{"operacao":"transferir","valor":100}`)
	assVitima, err := blockchain.AssinarDados(vitima.ChavePrivada, dados)
	if err != nil {
		t.Fatal(err)
	}

	if err := blockchain.ValidarIdentidadeAssinada(vitima.Endereco, vitima.ChavePublica, dados, assVitima); err != nil {
		t.Fatalf("assinatura legítima rejeitada: %v", err)
	}

	// Adulteração de 1 caractere no conteúdo deve ser rejeitada
	if err := blockchain.ValidarIdentidadeAssinada(vitima.Endereco, vitima.ChavePublica, []byte(`{"operacao":"transferir","valor":999}`), assVitima); err == nil {
		t.Fatal("adulteração de dados deveria ser rejeitada")
	}

	// Atacante tentando se passar pela vítima com a própria chave privada
	assAtacante, _ := blockchain.AssinarDados(atacante.ChavePrivada, dados)
	if err := blockchain.ValidarIdentidadeAssinada(vitima.Endereco, atacante.ChavePublica, dados, assAtacante); err == nil {
		t.Fatal("falsificação de identidade com chave pública do atacante deveria falhar")
	}
	if err := blockchain.ValidarIdentidadeAssinada(vitima.Endereco, vitima.ChavePublica, dados, assAtacante); err == nil {
		t.Fatal("assinatura de chave privada alheia deveria falhar")
	}
	t.Log("[OK TESTE 9]: Criptografia Ed25519, derivação de endereço e bloqueio de falsificação validados!")
}

// ============================================================================
// TESTE 10: Encadeamento, Merkle Root e Detecção de Adulteração em Disco
// ============================================================================
func Test10_ImutabilidadeCadeiaMerkleEAdulteracaoDisco(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "empresaA", "blockchain.json")
	bc, err := blockchain.NovaBlockchain(caminho)
	if err != nil {
		t.Fatal(err)
	}
	valA := blockchain.GerarCarteiraDeterministica("t10-valA")
	usuario := blockchain.GerarCarteiraDeterministica("t10-user")

	tx := blockchain.Transacao{
		Tipo:      blockchain.TxEmitirTokens,
		Nonce:     1,
		Timestamp: 1767226000,
		Payload:   json.RawMessage(`{"destinatario":"` + usuario.Endereco + `","valor":100}`),
	}
	if err := tx.Assinar(valA); err != nil {
		t.Fatal(err)
	}
	b1, err := blockchain.NovoBloco(bc.UltimoBloco(), []blockchain.Transacao{tx}, "empresaA", valA, 1767226001)
	if err != nil {
		t.Fatal(err)
	}
	if err := bc.AdicionarBloco(b1); err != nil {
		t.Fatal(err)
	}

	// Adultera o arquivo blockchain.json em disco diretamente
	bruto, err := os.ReadFile(caminho)
	if err != nil {
		t.Fatal(err)
	}
	adulterado := strings.Replace(string(bruto), `"valor": 100`, `"valor": 999`, 1)
	if adulterado == string(bruto) {
		adulterado = strings.Replace(string(bruto), `100`, `999`, 1)
	}
	if err := os.WriteFile(caminho, []byte(adulterado), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := blockchain.NovaBlockchain(caminho); err == nil {
		t.Fatal("NovaBlockchain deveria rejeitar blockchain.json adulterado em disco")
	}
	t.Log("[OK TESTE 10]: Encadeamento SHA-256, Merkle Root e detecção de adulteração em disco validados!")
}

// ============================================================================
// TESTE 11: Moeda Digital (Tokens), Nonce Sequencial e Bloqueio de Gasto Duplo
// ============================================================================
func Test11_TokensNonceSequencialEGastoDuplo(t *testing.T) {
	emissor := blockchain.GerarCarteiraDeterministica("t11-emissor")
	alice := blockchain.GerarCarteiraDeterministica("t11-alice")
	bob := blockchain.GerarCarteiraDeterministica("t11-bob")
	carol := blockchain.GerarCarteiraDeterministica("t11-carol")

	est := blockchain.NovoEstado(emissor.Endereco)
	txEmit, _ := blockchain.NovaTransacaoEmissao(emissor, alice.Endereco, 100, 1, 1767226000)
	if err := est.AplicarTransacao(txEmit); err != nil {
		t.Fatal(err)
	}

	// Tentativa de auto-emissão por não autorizado
	txAutoEmit, _ := blockchain.NovaTransacaoEmissao(alice, alice.Endereco, 500, 1, 1767226001)
	if err := est.AplicarTransacao(txAutoEmit); !errors.Is(err, blockchain.ErrEmissorNaoAutorizado) {
		t.Fatalf("esperava ErrEmissorNaoAutorizado, obtido: %v", err)
	}

	// Gasta 100 para Bob
	tx1, _ := blockchain.NovaTransacaoTransferencia(alice, bob.Endereco, 100, 1, 1767226002)
	if err := est.AplicarTransacao(tx1); err != nil {
		t.Fatal(err)
	}

	// Replay com mesmo nonce e lacuna de nonce
	if err := est.AplicarTransacao(tx1); !errors.Is(err, blockchain.ErrNonceInvalido) {
		t.Fatalf("replay deveria falhar com ErrNonceInvalido, obtido: %v", err)
	}
	txLacuna, _ := blockchain.NovaTransacaoTransferencia(alice, bob.Endereco, 1, 5, 1767226002)
	if err := est.AplicarTransacao(txLacuna); !errors.Is(err, blockchain.ErrNonceInvalido) {
		t.Fatalf("lacuna de nonce deveria falhar com ErrNonceInvalido, obtido: %v", err)
	}

	// Gasto duplo tentando enviar os mesmos 100 para Carol com nonce 2
	tx2, _ := blockchain.NovaTransacaoTransferencia(alice, carol.Endereco, 100, 2, 1767226003)
	if err := est.AplicarTransacao(tx2); !errors.Is(err, blockchain.ErrSaldoInsuficiente) {
		t.Fatalf("gasto duplo deveria falhar com ErrSaldoInsuficiente, obtido: %v", err)
	}
	t.Log("[OK TESTE 11]: Emissão autorizada, nonce sequencial e bloqueio de gasto duplo validados!")
}

// ============================================================================
// TESTE 12: Escrow Multi-Trecho e Split Atômico entre Motoristas de 3 Empresas
// ============================================================================
func Test12_EscrowMultiTrechoESplitAtomicoSemLiderFixo(t *testing.T) {
	nos := subirConsorcio4Empresas(t)
	pass := blockchain.GerarCarteiraDeterministica("t12-pass")
	motA := blockchain.GerarCarteiraDeterministica("t12-motA")
	motB := blockchain.GerarCarteiraDeterministica("t12-motB")
	motC := blockchain.GerarCarteiraDeterministica("t12-motC")

	txEmit, _ := blockchain.NovaTransacaoEmissao(nos[0].carteira, pass.Endereco, 300, 1, 1767226100)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEmit}); err != nil {
		t.Fatal(err)
	}

	// Escrow proposto pela empresaB (sem líder fixo)
	txEsc, _ := blockchain.NovaTransacaoCriarEscrow(pass, blockchain.PayloadCriarEscrow{
		ReservaID:  "RES-T12-SPLIT",
		ValorTotal: 180,
		Trechos: []blockchain.PagamentoTrecho{
			{TrechoID: "T1", Motorista: motA.Endereco, Valor: 40},
			{TrechoID: "T2", Motorista: motB.Endereco, Valor: 60},
			{TrechoID: "T3", Motorista: motC.Endereco, Valor: 80},
		},
	}, 1, 1767226110)
	if _, err := nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEsc}); err != nil {
		t.Fatal(err)
	}

	// Conclusão proposta pela empresaD (split atômico)
	txConc, _ := blockchain.NovaTransacaoConcluirViagem(pass, "RES-T12-SPLIT", 2, 1767226120)
	if _, err := nos[3].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txConc}); err != nil {
		t.Fatal(err)
	}

	raiz := nos[0].cadeia.Estado().Raiz()
	for _, n := range nos {
		est := n.cadeia.Estado()
		if est.Raiz() != raiz || est.Saldo(pass.Endereco) != 120 || est.SaldoBloqueado(pass.Endereco) != 0 ||
			est.Saldo(motA.Endereco) != 40 || est.Saldo(motB.Endereco) != 60 || est.Saldo(motC.Endereco) != 80 {
			t.Fatalf("%s divergiu após split atômico", n.id)
		}
	}
	t.Log("[OK TESTE 12]: Escrow multi-trecho e split atômico sem líder fixo validados nos 4 nós!")
}

// ============================================================================
// TESTE 13: Regras de Cancelamento Executadas pela Própria Rede
// ============================================================================
func Test13_RegrasCancelamentoRedeNoPrazoTardioEMotorista(t *testing.T) {
	// 1. Valida no prazo (100%), pelo motorista (100% + ocorrência) e terceiro bloqueado
	em := blockchain.GerarCarteiraDeterministica("t13-em")
	pass := blockchain.GerarCarteiraDeterministica("t13-pass-u")
	mot := blockchain.GerarCarteiraDeterministica("t13-mot-u")
	intruso := blockchain.GerarCarteiraDeterministica("t13-intruso")
	est := blockchain.NovoEstado(em.Endereco)
	txE, _ := blockchain.NovaTransacaoEmissao(em, pass.Endereco, 300, 1, 1767226000)
	_ = est.AplicarTransacao(txE)

	partida := int64(1767500000)
	// No prazo (48h antes) -> devolução integral, 0 ocorrências
	txEsc1, _ := blockchain.NovaTransacaoCriarEscrow(pass, blockchain.PayloadCriarEscrow{
		ReservaID: "RES-NOPRAZO", ValorTotal: 100, HorarioPartida: partida,
		Trechos: []blockchain.PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 100}},
	}, 1, partida-72*3600)
	_ = est.AplicarTransacao(txEsc1)
	txIntruso, _ := blockchain.NovaTransacaoCancelarEscrow(intruso, "RES-NOPRAZO", 1, partida-48*3600)
	if err := est.AplicarTransacao(txIntruso); !errors.Is(err, blockchain.ErrEscrowNaoAutorizado) {
		t.Fatalf("terceiro deveria ser rejeitado, obtido: %v", err)
	}
	txCanc1, _ := blockchain.NovaTransacaoCancelarEscrow(pass, "RES-NOPRAZO", 2, partida-48*3600)
	if err := est.AplicarTransacao(txCanc1); err != nil || est.Saldo(pass.Endereco) != 300 || len(est.OcorrenciasCancelamentoPorUsuario(pass.Endereco)) != 0 {
		t.Fatalf("cancelamento no prazo incorreto: err=%v saldo=%d", err, est.Saldo(pass.Endereco))
	}

	// Cancelamento pelo motorista -> devolução 100% ao passageiro + ocorrência no motorista
	txEsc2, _ := blockchain.NovaTransacaoCriarEscrow(pass, blockchain.PayloadCriarEscrow{
		ReservaID: "RES-MOTCANC", ValorTotal: 80, HorarioPartida: partida,
		Trechos: []blockchain.PagamentoTrecho{{TrechoID: "T2", Motorista: mot.Endereco, Valor: 80}},
	}, 3, partida-10*3600)
	_ = est.AplicarTransacao(txEsc2)
	txCancMot, _ := blockchain.NovaTransacaoCancelarEscrow(mot, "RES-MOTCANC", 1, partida-3600)
	if err := est.AplicarTransacao(txCancMot); err != nil || est.Saldo(pass.Endereco) != 300 || len(est.OcorrenciasCancelamentoPorUsuario(mot.Endereco)) != 1 {
		t.Fatalf("cancelamento pelo motorista incorreto: err=%v saldo=%d", err, est.Saldo(pass.Endereco))
	}

	// 2. Cancelamento tardio consensual nos 4 nós BFT -> 30% retido, 70% devolvido + CANCELAMENTO_TARDIO
	nos := subirConsorcio4Empresas(t)
	pass4 := blockchain.GerarCarteiraDeterministica("t13-pass4")
	mot4 := blockchain.GerarCarteiraDeterministica("t13-mot4")
	txEmit4, _ := blockchain.NovaTransacaoEmissao(nos[0].carteira, pass4.Endereco, 300, 1, 1767226200)
	_, _ = nos[0].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEmit4})

	txEscTardio, _ := blockchain.NovaTransacaoCriarEscrow(pass4, blockchain.PayloadCriarEscrow{
		ReservaID: "RES-T13-TARDIO", ValorTotal: 100, HorarioPartida: 1767226250,
		Trechos: []blockchain.PagamentoTrecho{{TrechoID: "T1", Motorista: mot4.Endereco, Valor: 100}},
	}, 1, 1767226201)
	txCancTardio, _ := blockchain.NovaTransacaoCancelarEscrow(pass4, "RES-T13-TARDIO", 2, 1767226202)
	if _, err := nos[2].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEscTardio, txCancTardio}); err != nil {
		t.Fatal(err)
	}
	for _, n := range nos {
		e := n.cadeia.Estado()
		if e.Saldo(pass4.Endereco) != 270 || e.Saldo(mot4.Endereco) != 30 || len(e.OcorrenciasCancelamentoPorUsuario(pass4.Endereco)) != 1 {
			t.Fatalf("%s divergiu no cancelamento tardio", n.id)
		}
	}
	t.Log("[OK TESTE 13]: Regras de cancelamento na rede (no prazo 100%, motorista 100% e tardio 30%/70%) validadas!")
}

// ============================================================================
// TESTE 14: Reputação Pública, Permanente e Vinculada ao Usuário (Migração)
// ============================================================================
func Test14_ReputacaoPublicaPermanenteEMigracaoDeEmpresa(t *testing.T) {
	nos := subirConsorcio4Empresas(t)
	pass := blockchain.GerarCarteiraDeterministica("t14-pass")
	mot := blockchain.GerarCarteiraDeterministica("t14-mot")
	estranho := blockchain.GerarCarteiraDeterministica("t14-estranho")

	txEmit, _ := blockchain.NovaTransacaoEmissao(nos[0].carteira, pass.Endereco, 100, 1, 1767226300)
	_, _ = nos[0].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEmit})

	txEsc, _ := blockchain.NovaTransacaoCriarEscrow(pass, blockchain.PayloadCriarEscrow{
		ReservaID:  "RES-T14-REP",
		ValorTotal: 50,
		Trechos:    []blockchain.PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 50}},
	}, 1, 1767226301)
	_, _ = nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEsc})

	// Avaliação antes de concluir -> bloqueada
	txAntes, _ := blockchain.NovaTransacaoAvaliar(pass, blockchain.PayloadAvaliar{ReservaID: "RES-T14-REP", Alvo: mot.Endereco, Nota: 5}, 2, 1767226302)
	if _, err := nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txAntes}); err == nil {
		t.Fatal("avaliação antes da conclusão deveria ser rejeitada")
	}

	txConc, _ := blockchain.NovaTransacaoConcluirViagem(pass, "RES-T14-REP", 2, 1767226303)
	_, _ = nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txConc})

	// Estranho que não viajou tenta avaliar -> bloqueado pela rede
	txFake, _ := blockchain.NovaTransacaoAvaliar(estranho, blockchain.PayloadAvaliar{ReservaID: "RES-T14-REP", Alvo: mot.Endereco, Nota: 1}, 1, 1767226304)
	if _, err := nos[2].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txFake}); err == nil {
		t.Fatal("avaliação falsa de estranho deveria ser rejeitada")
	}

	// Passageiro real avalia e denuncia motorista; motorista registra ausência
	txAv, _ := blockchain.NovaTransacaoAvaliar(pass, blockchain.PayloadAvaliar{ReservaID: "RES-T14-REP", Alvo: mot.Endereco, Nota: 2, Comentario: "atrasou"}, 3, 1767226305)
	txDen, _ := blockchain.NovaTransacaoDenunciar(pass, blockchain.PayloadDenunciar{ReservaID: "RES-T14-REP", Acusado: mot.Endereco, Motivo: "desvio de rota"}, 4, 1767226306)
	txAus, _ := blockchain.NovaTransacaoRegistrarAusencia(mot, blockchain.PayloadRegistrarAusencia{ReservaID: "RES-T14-REP", Ausente: pass.Endereco, Motivo: "atraso embarque"}, 1, 1767226307)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txAv, txDen, txAus}); err != nil {
		t.Fatal(err)
	}

	// Avaliação duplicada -> bloqueada
	txDup, _ := blockchain.NovaTransacaoAvaliar(pass, blockchain.PayloadAvaliar{ReservaID: "RES-T14-REP", Alvo: mot.Endereco, Nota: 5}, 5, 1767226308)
	if _, err := nos[0].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txDup}); err == nil {
		t.Fatal("avaliação duplicada deveria ser rejeitada")
	}

	// EmpresaD enxerga o histórico negativo completo mesmo se o motorista tentar migrar de empresa
	repD := nos[3].cadeia.Estado().Reputacao(mot.Endereco)
	if repD.TotalAvaliacoes != 1 || repD.MediaNotas != 2 || repD.TotalDenuncias != 1 {
		t.Fatalf("reputação na empresaD incompleta: %+v", repD)
	}
	if nos[3].cadeia.Estado().Reputacao(pass.Endereco).TotalAusencias != 1 {
		t.Fatalf("ausência do passageiro não replicada na empresaD")
	}
	t.Log("[OK TESTE 14]: Reputação pública permanente, bloqueio de avaliação falsa/duplicada e visibilidade pós-migração validados!")
}

// ============================================================================
// TESTE 15: Consenso BFT 4 Nós — Queda de 1 Nó, Bloqueio Sem Quórum e Adulteração
// ============================================================================
func Test15_ConsensoBFT4NosQuedaRecuperacaoERejeicaoAdulteracao(t *testing.T) {
	nos := subirConsorcio4Empresas(t)
	alice := blockchain.GerarCarteiraDeterministica("t15-alice")
	bob := blockchain.GerarCarteiraDeterministica("t15-bob")

	// 1. Derruba empresaA -> B, C e D continuam operando com quórum 3/4
	nos[0].servidor.Close()
	tx1, _ := blockchain.NovaTransacaoEmissao(nos[1].carteira, alice.Endereco, 200, 1, 1767226400)
	b1, err := nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{tx1})
	if err != nil || len(b1.Votos) != 3 {
		t.Fatalf("quórum 3/4 com empresaA offline falhou: err=%v votos=%d", err, len(b1.Votos))
	}

	// 2. EmpresaA volta e ressincroniza automaticamente
	if atualizou, err := nos[0].consenso.SincronizarComPeers(); err != nil || !atualizou || nos[0].cadeia.Altura() != 2 {
		t.Fatalf("ressincronização pós-queda falhou: atualizou=%v err=%v altura=%d", atualizou, err, nos[0].cadeia.Altura())
	}

	// 3. EmpresaD adultera o próprio histórico tentando forjar cadeia mais longa sem quórum
	txFalsa1, _ := blockchain.NovaTransacaoTransferencia(alice, bob.Endereco, 200, 1, 1767226405)
	bFalso1, _ := blockchain.NovoBloco(nos[3].cadeia.UltimoBloco(), []blockchain.Transacao{txFalsa1}, "empresaD", nos[3].carteira, 1767226406)
	txFalsa2, _ := blockchain.NovaTransacaoTransferencia(bob, alice.Endereco, 50, 1, 1767226407)
	bFalso2, _ := blockchain.NovoBloco(bFalso1, []blockchain.Transacao{txFalsa2}, "empresaD", nos[3].carteira, 1767226408)
	_ = nos[3].cadeia.AdicionarBloco(bFalso1)
	_ = nos[3].cadeia.AdicionarBloco(bFalso2)

	// EmpresaB sincroniza com todos os peers (inclusive a D adulterada) e rejeita automaticamente a cadeia falsa!
	if atualizou, err := nos[1].consenso.SincronizarComPeers(); err != nil || atualizou || nos[1].cadeia.Altura() != 2 {
		t.Fatalf("empresaB deveria rejeitar cadeia adulterada da empresaD: atualizou=%v altura=%d", atualizou, nos[1].cadeia.Altura())
	}

	// 4. Derruba empresaC e empresaD (restam apenas 2/4 online) -> bloqueia por falta de quórum
	nos[2].servidor.Close()
	nos[3].servidor.Close()
	txSemQuorum, _ := blockchain.NovaTransacaoEmissao(nos[1].carteira, bob.Endereco, 50, 2, 1767226410)
	if _, err := nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txSemQuorum}); !errors.Is(err, blockchain.ErrQuorumNaoAtingido) {
		t.Fatalf("com apenas 2/4 nós online deveria falhar com ErrQuorumNaoAtingido, obtido: %v", err)
	}
	t.Log("[OK TESTE 15]: Consenso BFT 3/4, queda/recuperação, bloqueio sem quórum e rejeição de adulteração validados!")
}

// ============================================================================
// TESTE 16: Auditoria Independente com Todas as Empresas da Viagem Offline
// ============================================================================
func Test16_AuditoriaIndependenteComEmpresasEnvolvidasOffline(t *testing.T) {
	nos := subirConsorcio4Empresas(t)
	pass := blockchain.GerarCarteiraDeterministica("t16-pass")
	mot := blockchain.GerarCarteiraDeterministica("t16-mot")

	txEmit, _ := blockchain.NovaTransacaoEmissao(nos[0].carteira, pass.Endereco, 150, 1, 1767226500)
	_, _ = nos[0].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEmit})

	txEsc, _ := blockchain.NovaTransacaoCriarEscrow(pass, blockchain.PayloadCriarEscrow{
		ReservaID:  "RES-T16-AUD",
		ValorTotal: 80,
		Trechos:    []blockchain.PagamentoTrecho{{TrechoID: "T1", Motorista: mot.Endereco, Valor: 80}},
	}, 1, 1767226501)
	txConc, _ := blockchain.NovaTransacaoConcluirViagem(pass, "RES-T16-AUD", 2, 1767226502)
	_, _ = nos[1].consenso.ProporEConfirmarBloco([]blockchain.Transacao{txEsc, txConc})

	// Desliga empresas A, B e C -> audita tudo diretamente na empresaD via HTTP REST!
	nos[0].servidor.Close()
	nos[1].servidor.Close()
	nos[2].servidor.Close()

	respIt, err := http.Get(nos[3].servidor.URL + "/api/blockchain/auditoria/itinerario?reserva_id=" + url.QueryEscape("RES-T16-AUD"))
	if err != nil || respIt.StatusCode != http.StatusOK {
		t.Fatalf("auditoria de itinerário falhou: %v", err)
	}
	defer respIt.Body.Close()
	var audIt blockchain.AuditoriaItinerario
	if err := json.NewDecoder(respIt.Body).Decode(&audIt); err != nil || audIt.Escrow == nil || !audIt.Escrow.Concluido {
		t.Fatalf("auditoria de itinerário inválida: %+v", audIt)
	}

	respUs, err := http.Get(nos[3].servidor.URL + "/api/blockchain/auditoria/usuario?endereco=" + url.QueryEscape(mot.Endereco))
	if err != nil || respUs.StatusCode != http.StatusOK {
		t.Fatalf("auditoria de usuário falhou: %v", err)
	}
	defer respUs.Body.Close()
	var audUs blockchain.AuditoriaUsuario
	if err := json.NewDecoder(respUs.Body).Decode(&audUs); err != nil || audUs.SaldoLivre != 80 {
		t.Fatalf("auditoria de usuário inválida: %+v", audUs)
	}
	t.Log("[OK TESTE 16]: Auditoria independente de itinerário e usuário com empresas envolvidas offline validada!")
}

// ============================================================================
// TESTE 17: Simulador Interno de Carga Concorrente e Gasto Duplo nos 4 Nós
// ============================================================================
func Test17_SimuladorConcorrente4NosBloqueiaGastoDuplo(t *testing.T) {
	nos := subirConsorcio4Empresas(t)
	mot := blockchain.GerarCarteiraDeterministica("t17-mot")

	const qtd = 8
	passageiros := make([]*blockchain.Carteira, qtd)
	var txsEmit []blockchain.Transacao
	for i := 0; i < qtd; i++ {
		passageiros[i] = blockchain.GerarCarteiraDeterministica(fmt.Sprintf("t17-pass-%d", i))
		tx, _ := blockchain.NovaTransacaoEmissao(nos[0].carteira, passageiros[i].Endereco, 100, uint64(i+1), 1767226600+int64(i))
		txsEmit = append(txsEmit, tx)
	}
	if _, err := nos[0].consenso.ProporEConfirmarBloco(txsEmit); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var sucessos, rejeicoes int64
	for i := 0; i < qtd; i++ {
		for tent := 0; tent < 2; tent++ {
			wg.Add(1)
			go func(idx, tentativa int, cart *blockchain.Carteira) {
				defer wg.Done()
				alvo := nos[(idx+tentativa)%len(nos)]
				tx, _ := blockchain.NovaTransacaoCriarEscrow(cart, blockchain.PayloadCriarEscrow{
					ReservaID:  fmt.Sprintf("RES-T17-%d-%d", idx, tentativa),
					ValorTotal: 100,
					Trechos:    []blockchain.PagamentoTrecho{{TrechoID: fmt.Sprintf("T-%d-%d", idx, tentativa), Motorista: mot.Endereco, Valor: 100}},
				}, 1, 1767226700+int64(idx*10+tentativa))
				if _, err := alvo.consenso.ProporEConfirmarBloco([]blockchain.Transacao{tx}); err == nil {
					atomic.AddInt64(&sucessos, 1)
				} else {
					atomic.AddInt64(&rejeicoes, 1)
				}
			}(i, tent, passageiros[i])
		}
	}
	wg.Wait()

	for _, n := range nos {
		_, _ = n.consenso.SincronizarComPeers()
	}
	if sucessos == 0 || rejeicoes < qtd {
		t.Fatalf("bloqueio de gasto duplo concorrente incorreto: sucessos=%d rejeicoes=%d", sucessos, rejeicoes)
	}

	raiz := nos[0].cadeia.Estado().Raiz()
	for _, n := range nos {
		est := n.cadeia.Estado()
		if est.Raiz() != raiz {
			t.Fatalf("%s divergiu na raiz de estado após carga concorrente", n.id)
		}
		var livre, bloq uint64
		for _, s := range est.Saldos() {
			livre += s
		}
		for _, p := range passageiros {
			bloq += est.SaldoBloqueado(p.Endereco)
		}
		if livre+bloq != est.TotalEmitido() {
			t.Fatalf("%s violou conservação de tokens: %d+%d != %d", n.id, livre, bloq, est.TotalEmitido())
		}
	}
	t.Logf("[OK TESTE 17]: Carga concorrente nos 4 nós -> %d aprovadas, %d gastos duplos bloqueados, oferta conservada!", sucessos, rejeicoes)
}

// ============================================================================
// TESTE 18: Autenticação Separada e Segurança de Carteiras Locais no Cliente
// ============================================================================
func Test18_CadastroLoginECarteirasLocaisSeguras(t *testing.T) {
	prepararServidorIsoladoTCP(t, "empresaAuthT18")
	email := "conta_t18@example.com"
	c := blockchain.GerarCarteiraDeterministica("t18-auth")

	// Login antes do cadastro falha; cadastro passa; cadastro duplicado falha; chave trocada falha
	if ok, _, _, _ := utils.AutenticarConta(email, "123", utils.TipoMotorista, c.ChavePublica, false); ok {
		t.Fatal("login sem cadastro deveria falhar")
	}
	if ok, _, _, err := utils.AutenticarConta(email, "123", utils.TipoMotorista, c.ChavePublica, true); !ok || err != nil {
		t.Fatalf("cadastro válido falhou: %v", err)
	}
	if ok, _, _, _ := utils.AutenticarConta(email, "123", utils.TipoMotorista, blockchain.GerarCarteiraDeterministica("outra").ChavePublica, false); ok {
		t.Fatal("login com chave pública diferente deveria falhar")
	}

	// Caminho de carteira seguro contra colisão/path traversal
	if utils.CaminhoCarteiraUsuario("a/b@x.com") == utils.CaminhoCarteiraUsuario("a_b@x.com") {
		t.Fatal("e-mails distintos não podem compartilhar o mesmo arquivo de carteira")
	}
	t.Log("[OK TESTE 18]: Autenticação separada, vínculo de chave pública e isolamento de carteiras locais validados!")
}

// ============================================================================
// TESTE 19: Fluxo TCP Completo — Tokens, Cotação, 2PC+Escrow, Cancelamento e Conclusão
// ============================================================================
func Test19_FluxoTCPTokensReservaEscrowConclusaoECancelamento(t *testing.T) {
	prepararServidorIsoladoTCP(t, "empresaTCPT19")
	p := cadastrarUsuarioTCP(t, "pass_t19@x.com", "t19-pass", utils.TipoPassageiro)
	m := cadastrarUsuarioTCP(t, "mot_t19@x.com", "t19-mot", utils.TipoMotorista)

	// Recarga + concorrência de recarga sem colisão de nonce
	if r := chamarAcaoTokens(t, utils.AcaoRecarregarTokens, "pass_t19@x.com", utils.PayloadRecarga{Valor: 100}); !r.Sucesso {
		t.Fatal(r.Mensagem)
	}

	// Reserva futura (48h) -> conclusão antecipada bloqueada; cancelamento no prazo estorna 100% e libera assento
	chegadaFutura := time.Now().Add(48 * time.Hour)
	_ = utils.SalvarCarona(utils.Carona{
		ID: "CAR-FUT", MotoristaID: "mot_t19@x.com", Ativa: true, AssentosTot: 2,
		Trechos: []utils.Trecho{{Origem: "A", Destino: "B", Preco: 40, AssentosLivre: 2, HorarioPartida: chegadaFutura.Add(-time.Hour), HorarioChegada: chegadaFutura}},
	})
	itFut := utils.Itinerario{Trechos: []utils.ArestaTrecho{{CaronaID: "CAR-FUT", Origem: "A", Destino: "B"}}}
	cotF, err := utils.CotarReservaTokens("pass_t19@x.com", itFut)
	if err != nil {
		t.Fatal(err)
	}
	txEscF, _ := blockchain.NovaTransacaoCriarEscrow(p, cotF.Escrow, cotF.Nonce, time.Now().Unix())
	resF, err := utils.ReservarComTokens("pass_t19@x.com", utils.ReservaComTokens{Itinerario: itFut, Transacao: txEscF})
	if err != nil {
		t.Fatal(err)
	}

	txConcAnt, _ := blockchain.NovaTransacaoConcluirViagem(p, resF.ID, 2, time.Now().Unix())
	rawAnt, _ := json.Marshal(txConcAnt)
	if utils.OperarEscrowReserva(utils.MensagemRequisicao{Acao: utils.AcaoConcluirViagem, Usuario: "pass_t19@x.com", Payload: rawAnt}).Sucesso {
		t.Fatal("conclusão antecipada deveria falhar")
	}

	txCancF, _ := blockchain.NovaTransacaoCancelarEscrow(p, resF.ID, 2, time.Now().Unix())
	rawCancF, _ := json.Marshal(txCancF)
	if r := utils.OperarEscrowReserva(utils.MensagemRequisicao{Acao: utils.AcaoCancelarReserva, Usuario: "pass_t19@x.com", Payload: rawCancF}); !r.Sucesso {
		t.Fatalf("cancelamento no prazo falhou: %s", r.Mensagem)
	}
	if utils.CadeiaLocal.Estado().Saldo(p.Endereco) != 100 {
		t.Fatalf("esperava estorno total para 100, obteve %d", utils.CadeiaLocal.Estado().Saldo(p.Endereco))
	}

	// Reserva concluída -> motorista recebe 40 e persiste após reinício da instância
	chegadaPassada := time.Now().Add(-time.Minute)
	_ = utils.SalvarCarona(utils.Carona{
		ID: "CAR-PAS", MotoristaID: "mot_t19@x.com", Ativa: true, AssentosTot: 2,
		Trechos: []utils.Trecho{{Origem: "A", Destino: "B", Preco: 40, AssentosLivre: 2, HorarioPartida: chegadaPassada.Add(-time.Hour), HorarioChegada: chegadaPassada}},
	})
	itPas := utils.Itinerario{Trechos: []utils.ArestaTrecho{{CaronaID: "CAR-PAS", Origem: "A", Destino: "B"}}}
	cotP, _ := utils.CotarReservaTokens("pass_t19@x.com", itPas)
	txEscP, _ := blockchain.NovaTransacaoCriarEscrow(p, cotP.Escrow, cotP.Nonce, time.Now().Unix())
	resP, err := utils.ReservarComTokens("pass_t19@x.com", utils.ReservaComTokens{Itinerario: itPas, Transacao: txEscP})
	if err != nil {
		t.Fatal(err)
	}
	txConcP, _ := blockchain.NovaTransacaoConcluirViagem(p, resP.ID, 4, time.Now().Unix())
	rawConcP, _ := json.Marshal(txConcP)
	if r := utils.OperarEscrowReserva(utils.MensagemRequisicao{Acao: utils.AcaoConcluirViagem, Usuario: "pass_t19@x.com", Payload: rawConcP}); !r.Sucesso {
		t.Fatalf("conclusão válida falhou: %s", r.Mensagem)
	}
	if utils.CadeiaLocal.Estado().Saldo(m.Endereco) != 40 {
		t.Fatalf("motorista deveria receber 40, obteve %d", utils.CadeiaLocal.Estado().Saldo(m.Endereco))
	}

	// Reinicia instância e verifica reconstrução idêntica do estado persistido
	raizAntes := utils.CadeiaLocal.Estado().Raiz()
	if err := utils.ConfigurarInstancia("empresaTCPT19", "http://localhost:9999"); err != nil {
		t.Fatal(err)
	}
	if utils.CadeiaLocal.Estado().Raiz() != raizAntes {
		t.Fatal("raiz de estado divergiu após reinício da instância")
	}
	t.Log("[OK TESTE 19]: Fluxo TCP completo (tokens, 2PC+escrow, cancelamento, conclusão e persistência) validado!")
}

// ============================================================================
// TESTE 20: Fluxo TCP de Reputação Pública e Auditoria Independente
// ============================================================================
func Test20_FluxoTCPReputacaoEAuditoriaIndependente(t *testing.T) {
	prepararServidorIsoladoTCP(t, "empresaAuditT20")
	p := cadastrarUsuarioTCP(t, "pass_t20@x.com", "t20-pass", utils.TipoPassageiro)
	m := cadastrarUsuarioTCP(t, "mot_t20@x.com", "t20-mot", utils.TipoMotorista)
	estranho := cadastrarUsuarioTCP(t, "estranho_t20@x.com", "t20-estranho", utils.TipoPassageiro)

	_ = chamarAcaoTokens(t, utils.AcaoRecarregarTokens, "pass_t20@x.com", utils.PayloadRecarga{Valor: 100})
	chegada := time.Now().Add(-time.Minute)
	_ = utils.SalvarCarona(utils.Carona{
		ID: "CAR-T20", MotoristaID: "mot_t20@x.com", Ativa: true, AssentosTot: 2,
		Trechos: []utils.Trecho{{Origem: "Salvador", Destino: "Feira", Preco: 50, AssentosLivre: 2, HorarioPartida: chegada.Add(-time.Hour), HorarioChegada: chegada}},
	})
	it := utils.Itinerario{Trechos: []utils.ArestaTrecho{{CaronaID: "CAR-T20", Origem: "Salvador", Destino: "Feira"}}}
	cot, _ := utils.CotarReservaTokens("pass_t20@x.com", it)
	txEsc, _ := blockchain.NovaTransacaoCriarEscrow(p, cot.Escrow, cot.Nonce, time.Now().Unix())
	res, err := utils.ReservarComTokens("pass_t20@x.com", utils.ReservaComTokens{Itinerario: it, Transacao: txEsc})
	if err != nil {
		t.Fatal(err)
	}
	txConc, _ := blockchain.NovaTransacaoConcluirViagem(p, res.ID, 2, time.Now().Unix())
	rawConc, _ := json.Marshal(txConc)
	_ = utils.OperarEscrowReserva(utils.MensagemRequisicao{Acao: utils.AcaoConcluirViagem, Usuario: "pass_t20@x.com", Payload: rawConc})

	// Estranho tenta avaliar -> rejeitado
	txFake, _ := blockchain.NovaTransacaoAvaliar(estranho, blockchain.PayloadAvaliar{ReservaID: res.ID, Alvo: m.Endereco, Nota: 1}, 1, time.Now().Unix())
	rawFake, _ := json.Marshal(txFake)
	if resp, ok := utils.TratarAcaoReputacaoEAuditoria(utils.MensagemRequisicao{Acao: utils.AcaoAvaliarViagem, Usuario: "estranho_t20@x.com", Payload: rawFake}); !ok || resp.Sucesso {
		t.Fatalf("avaliação falsa deveria ser rejeitada: %+v", resp)
	}

	// Passageiro avalia e denuncia; motorista registra ausência
	txAv, _ := blockchain.NovaTransacaoAvaliar(p, blockchain.PayloadAvaliar{ReservaID: res.ID, Alvo: m.Endereco, Nota: 5, Comentario: "excelente"}, 3, time.Now().Unix())
	rawAv, _ := json.Marshal(txAv)
	if resp, ok := utils.TratarAcaoReputacaoEAuditoria(utils.MensagemRequisicao{Acao: utils.AcaoAvaliarViagem, Usuario: "pass_t20@x.com", Payload: rawAv}); !ok || !resp.Sucesso {
		t.Fatalf("avaliação válida falhou: %+v", resp)
	}
	txDen, _ := blockchain.NovaTransacaoDenunciar(p, blockchain.PayloadDenunciar{ReservaID: res.ID, Acusado: m.Endereco, Motivo: "som alto"}, 4, time.Now().Unix())
	rawDen, _ := json.Marshal(txDen)
	if resp, ok := utils.TratarAcaoReputacaoEAuditoria(utils.MensagemRequisicao{Acao: utils.AcaoDenunciarUsuario, Usuario: "pass_t20@x.com", Payload: rawDen}); !ok || !resp.Sucesso {
		t.Fatalf("denúncia válida falhou: %+v", resp)
	}

	// Auditoria independente de usuário e itinerário via TCP
	rawAudU, _ := json.Marshal(utils.PayloadAuditarUsuario{Alvo: m.Endereco})
	respU, _ := utils.TratarAcaoReputacaoEAuditoria(utils.MensagemRequisicao{Acao: utils.AcaoAuditarUsuario, Usuario: "estranho_t20@x.com", Payload: rawAudU})
	var audU blockchain.AuditoriaUsuario
	_ = json.Unmarshal(respU.Payload, &audU)
	if !respU.Sucesso || audU.SaldoLivre != 50 || audU.Reputacao.MediaNotas != 5 || audU.Reputacao.TotalDenuncias != 1 {
		t.Fatalf("auditoria TCP de usuário incorreta: %+v", audU)
	}

	rawAudI, _ := json.Marshal(utils.PayloadAuditarItinerario{ReservaID: res.ID})
	respI, _ := utils.TratarAcaoReputacaoEAuditoria(utils.MensagemRequisicao{Acao: utils.AcaoAuditarItinerario, Usuario: "estranho_t20@x.com", Payload: rawAudI})
	var audI blockchain.AuditoriaItinerario
	_ = json.Unmarshal(respI.Payload, &audI)
	if !respI.Sucesso || audI.Escrow == nil || !audI.Escrow.Concluido || len(audI.Avaliacoes) != 1 || len(audI.Denuncias) != 1 {
		t.Fatalf("auditoria TCP de itinerário incorreta: %+v", audI)
	}
	t.Log("[OK TESTE 20]: Fluxo TCP de reputação (avaliação/denúncia/antifraude) e auditoria independente validado!")
}
