package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"vaiJunto/blockchain"
)

func main() {
	empresasFlag := flag.String("empresas", "empresaA,empresaB,empresaC,empresaD", "IDs das empresas do consórcio separados por vírgula")
	atualizarArquivos := flag.Bool("atualizar", true, "Atualiza automaticamente os arquivos ledger.env e .env")
	ativacao := flag.Uint64("ativacao-rodadas", 1, "Altura comum de ativação do consenso por rodadas; 1 para rede nova")
	flag.Parse()
	if *ativacao == 0 {
		panic("altura de ativação deve ser positiva")
	}

	var emissores []string
	var validadores []string
	var publica string
	var liderID string

	for _, raw := range strings.Split(*empresasFlag, ",") {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		c, e := blockchain.CarregarOuCriarCarteiraArquivo(filepath.Join("dados", id, "validador_key.json"))
		if e != nil {
			panic(e)
		}
		emissores = append(emissores, c.Endereco)
		validadores = append(validadores, fmt.Sprintf("%s=%s", c.Endereco, c.ChavePublica))
		if liderID == "" {
			liderID = id
			publica = c.ChavePublica
		}
	}

	blocoEnv := fmt.Sprintf("VJ_LEDGER_LIDER_ID=%s\nVJ_LEDGER_LIDER_PUBLICA=%s\nVJ_LEDGER_LIDER_URL=http://%s:9081\nVJ_EMISSORES=%s\nVJ_VALIDADORES=%s\nVJ_RODADA_ATIVACAO=%d\n",
		liderID, publica, liderID, strings.Join(emissores, ","), strings.Join(validadores, ","), *ativacao)

	if *atualizarArquivos {
		if err := os.WriteFile("ledger.env", []byte(blocoEnv), 0644); err != nil {
			panic(err)
		}
		if err := atualizarDotEnv(".env", blocoEnv); err != nil {
			panic(err)
		}
	}

	fmt.Print(blocoEnv)
	_ = os.Stdout.Sync()
}

// atualizarDotEnv preserva as linhas IP_* do .env existente e substitui/adiciona as variáveis VJ_*.
func atualizarDotEnv(caminho, blocoVJ string) error {
	var linhasPreservadas []string
	if dados, err := os.ReadFile(caminho); err == nil {
		for _, linha := range strings.Split(strings.ReplaceAll(string(dados), "\r\n", "\n"), "\n") {
			l := strings.TrimSpace(linha)
			if l == "" || strings.HasPrefix(l, "VJ_") {
				continue
			}
			linhasPreservadas = append(linhasPreservadas, linha)
		}
	}

	var saida strings.Builder
	for _, l := range linhasPreservadas {
		saida.WriteString(l)
		saida.WriteString("\n")
	}
	if len(linhasPreservadas) > 0 {
		saida.WriteString("\n")
	}
	saida.WriteString(blocoVJ)
	return os.WriteFile(caminho, []byte(saida.String()), 0644)
}
