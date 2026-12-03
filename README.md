# VaiJunto — Consórcio de Caronas Compartilhadas com Blockchain

Sistema distribuído de caronas compartilhadas com livro-razão distribuído (*blockchain*) permissionado, desenvolvido para a disciplina **TEC502 — Concorrência e Conectividade** (UEFS), integrando a arquitetura federada do Problema 2 com a camada descentralizada de pagamentos, *escrow*, regras de cancelamento, reputação permanente e auditoria independente do **Problema 3**.

---

## 1. Visão Geral da Arquitetura

O consórcio é composto por **4 empresas independentes** (`empresaA`, `empresaB`, `empresaC`, `empresaD`), cada uma executada em um **contêiner Docker isolado** com armazenamento próprio (`dados/<empresa>/`), sem servidor central e sem banco de dados compartilhado.

```text
Clientes (Motorista / Passageiro)  ── assinam transações localmente com chave privada Ed25519
     │ TCP (:8081..:8084)
     ▼
┌─────────────────────┐      REST P2P (:9081..:9084)      ┌─────────────────────┐
│  Servidor Empresa A │◄─────────────────────────────────►│  Servidor Empresa B │
│  BFS + 2PC + BFT    │   Heartbeat, BFS, 2PC, Consenso   │  BFS + 2PC + BFT    │
│  dados/empresaA/    │                                   │  dados/empresaB/    │
└──────────▲──────────┘                                   └──────────▲──────────┘
           │                                                         │
           ▼                                                         ▼
┌─────────────────────┐      REST P2P (:9081..:9084)      ┌─────────────────────┐
│  Servidor Empresa C │◄─────────────────────────────────►│  Servidor Empresa D │
│  BFS + 2PC + BFT    │   Quórum BFT = 3 de 4 empresas    │  BFS + 2PC + BFT    │
│  dados/empresaC/    │                                   │  dados/empresaD/    │
└─────────────────────┘                                   └─────────────────────┘
```

### Separação de Responsabilidades
- **Camada Operacional (Problema 2 — preservada):** autenticação TCP, busca federada de itinerários (BFS), reserva atômica de assentos via Two-Phase Commit (2PC) com precedência por Relógio Lógico de Lamport, Heartbeat e recuperação pós-queda.
- **Camada Blockchain (Problema 3 — nova):** moeda digital (tokens), prevenção de gasto duplo, *escrow* acoplado à reserva com *split* atômico na conclusão, regras de cancelamento executadas pela rede, reputação imutável vinculada ao usuário, consenso BFT sem líder fixo e auditoria independente.

---

## 2. Conceitos e Garantias de Segurança

Esta seção documenta os fundamentos técnicos que sustentam a segurança e a auditabilidade da solução.

### 2.1 Identidade Criptográfica, Autenticidade e Não-Repúdio (`blockchain/crypto.go`)
- Cada participante (passageiro, motorista e nó validador de empresa) possui um par de chaves assimétricas **Ed25519** (`crypto/ed25519`).
- A **chave privada** do usuário é armazenada exclusivamente na máquina cliente (`carteiras/`, permissão `0600`) e **nunca é enviada ao servidor**. A empresa armazena apenas a chave pública e o endereço derivado.
- O endereço público é derivado deterministicamente por `VJ-` + primeiros 40 caracteres hexadecimais de `SHA-256(ChavePublica)`.
- **Dupla trava de validação (`ValidarIdentidadeAssinada`):**
  1. Recalcula `DerivarEndereco(ChavePublica)` e verifica igualdade com o remetente declarado (impede uso de chave própria tentando se passar por outro endereço).
  2. Executa `ed25519.Verify` sobre os bytes canônicos da transação (qualquer alteração de 1 bit invalida a assinatura e impede falsificação).

### 2.2 Imutabilidade, Merkle Tree e Persistência Isolada (`blockchain/bloco.go`, `blockchain/cadeia.go`)
- Cada transação tem seu identificador definido por `ID = SHA-256(BytesAssinaveis)` com compactação canônica do payload JSON.
- As transações de cada bloco são agregadas em uma **Árvore de Merkle (`CalcularMerkleRoot`)**, cujo hash raiz compõe o cabeçalho do bloco junto com `Indice`, `Timestamp`, `HashAnterior` e identidade do proponente.
- Todos os nós iniciam do mesmo **Bloco Gênesis determinístico** (`Indice = 0`, `Timestamp = 1767225600`).
- A gravação em `dados/<empresa>/blockchain.json` é atômica (escrita em `.tmp` seguida de `os.Rename`), e toda a cadeia é revalidada no boot (`ValidarCadeia`).

### 2.3 Moeda Digital (Tokens) e Prevenção de Gasto Duplo (`blockchain/estado.go`)
- O estado atual (`Estado`: saldos livres, saldos bloqueados em *escrow*, nonces e reputação) é uma **máquina de estados determinística** derivada exclusivamente da aplicação sequencial dos blocos válidos.
- **Nonce estritamente sequencial:** cada endereço deve usar exatamente `ultimo_nonce + 1`. Isso elimina ataques de *replay* (reenvio de transação antiga), lacunas e gasto duplo concorrente.
- **Emissão restrita:** apenas endereços listados em `VJ_EMISSORES` podem assinar `EMITIR_TOKENS`.
- **Atomicidade de bloco (`visaoEstado`):** todas as transações de um bloco são aplicadas em um *overlay* em memória; se qualquer uma falhar, o bloco inteiro é rejeitado sem alterar o estado.
- **Raiz de estado (`Estado.Raiz()`):** hash SHA-256 determinístico de saldos, nonces, *escrows*, cancelamentos e reputação, permitindo verificar instantaneamente a convergência entre os 4 nós.

### 2.4 Escrow na Reserva e Distribuição Atômica (`blockchain/escrow.go`, `utils/reserva_tokens.go`)
- Antes da reserva, o servidor realiza cotação segura (`COTAR_RESERVA`) consultando preço, horário de partida e endereço criptográfico (`VJ-...`) dos motoristas diretamente nos servidores donos de cada trecho.
- A confirmação da reserva acopla o **2PC dos assentos** à transação assinada `CRIAR_ESCROW`, bloqueando os créditos do passageiro no ledger.
- Na conclusão da viagem (`CONCLUIR_VIAGEM`), os valores de todos os trechos são creditados **atomicamente na mesma transação** aos respectivos motoristas (pertencentes a empresas distintas). Não é possível pagar parte dos motoristas e deixar outra parte sem receber.

### 2.5 Regras de Cancelamento Aplicadas pela Própria Rede (`blockchain/cancelamento.go`)
- A decisão de devolução e retenção é executada deterministicamente pela máquina de estados usando o **`Timestamp` consensual do bloco** (e nunca o relógio local do servidor que recebeu o pedido):
  - **Cancelamento no prazo** (`timestampBloco <= HorarioPartida - 24h`): devolução de **100%** ao passageiro, sem ocorrência negativa.
  - **Cancelamento tardio pelo passageiro** (`timestampBloco > HorarioPartida - 24h`): retenção de **30%** distribuída proporcionalmente aos motoristas de cada trecho, devolução de **70%** ao passageiro e registro automático de `CANCELAMENTO_TARDIO` no histórico do passageiro.
  - **Cancelamento pelo motorista:** devolução de **100%** ao passageiro e registro automático de `CANCELAMENTO_MOTORISTA` vinculado ao motorista.

### 2.6 Reputação Pública, Permanente e Vinculada ao Usuário (`blockchain/reputacao.go`)
- Avaliações (`AVALIAR`), ausências no embarque (`REGISTRAR_AUSENCIA`), denúncias (`DENUNCIAR`) e cancelamentos penalizados são gravados em modo *append-only* (não existem operações de edição, exclusão ou ocultação no ledger).
- Todos os registros são vinculados ao endereço `VJ-...` do usuário, acompanhando-o caso migre para outra empresa do consórcio.
- A rede valida que autor e alvo realmente participaram daquele `ReservaID` (em papéis complementares `passageiro <-> motorista`), impede avaliação antes da conclusão da viagem e bloqueia registros duplicados.

### 2.7 Consenso BFT por Quórum, Tolerância a Falhas e Rejeição de Adulteração (`blockchain/consenso.go`)
- O consórcio permissionado de $N = 4$ empresas adota quórum BFT de $2f + 1 = 3$ assinaturas válidas (`QuorumMinimo(4) == 3`), tolerando $f = 1$ nó fora do ar **ou** $f = 1$ nó com histórico adulterado.
- **Sem líder fixo:** qualquer uma das 4 empresas pode propor blocos (`POST /api/blockchain/propor`), coletar votos Ed25519 em paralelo e confirmar (`POST /api/blockchain/confirmar`) ao atingir quórum. Disputas simultâneas na mesma altura são resolvidas deterministicamente pelo menor endereço de proponente, sem deadlock.
- **Controle de validadores (`VJ_VALIDADORES`):** impede que nós não autorizados participem do quórum.
- **Rejeição automática de adulteração (`ValidarCadeiaComQuorum` + `SincronizarComPeers`):**
  - Se um nó alterar seu `blockchain.json`, a verificação estrutural detecta a quebra de hash/Merkle/assinatura no boot.
  - Mesmo que um nó malicioso tente forjar uma cadeia mais longa recalculando hashes locais, ele não consegue falsificar as assinaturas Ed25519 dos outros validadores para atingir quórum `3/4`; os demais nós rejeitam automaticamente a cadeia adulterada durante a sincronização periódica sem intervenção manual.

### 2.8 Auditoria Independente (`blockchain/auditoria.go`)
- Como cada empresa mantém uma cópia completa e validada da blockchain, qualquer participante pode auditar o histórico completo de um usuário (saldos, reputação e transações) ou de um itinerário (escrow, trechos, pagamentos, cancelamentos e ocorrências) via CLI ou REST (`/api/blockchain/auditoria/usuario` e `/api/blockchain/auditoria/itinerario`), mesmo com os servidores das empresas originalmente envolvidas offline.

---

## 3. Estrutura do Repositório

```text
vaijunto_blockchain/
├── main.go                           # Servidor da empresa (Fila TCP + REST Consórcio + Consenso BFT)
├── blockchain/
│   ├── crypto.go                     # Carteiras Ed25519, derivação de endereço VJ-... e assinaturas
│   ├── bloco.go                      # Transacao, Bloco, VotoValidador, Merkle Root e Bloco Gênesis
│   ├── cadeia.go                     # Persistência atômica em blockchain.json e validação da cadeia
│   ├── estado.go                     # Máquina de estados determinística (saldos, nonces, snapshot, Raiz)
│   ├── escrow.go                     # Escrow de reserva e split atômico na conclusão
│   ├── cancelamento.go               # Regras consensuais de cancelamento (no prazo, tardio 30%/70%, motorista)
│   ├── reputacao.go                  # Avaliações, ausências no embarque e denúncias imutáveis
│   ├── auditoria.go                  # Auditoria independente de usuário e de itinerário
│   ├── consenso.go                   # Consenso BFT por quórum (4 nós), sincronização e rotas REST
│   └── rede.go                       # Camada auxiliar legada de replicação (compatibilidade)
├── utils/
│   ├── protocolos.go                 # Entidades de domínio e protocolo TCP
│   ├── servicos.go                   # Grafo/BFS, persistência isolada e gestão de contas
│   ├── consorcio.go                  # API REST do consórcio, Heartbeat, Lamport, 2PC e acoplamento BFT
│   ├── tokens.go / tokens_cliente.go # Operações e menu CLI de carteira de tokens
│   ├── reserva_tokens.go             # Cotação segura e integração 2PC + Escrow
│   ├── ciclo_escrow.go               # Conclusão e cancelamento integrados à blockchain
│   ├── reputacao_auditoria.go        # Handlers TCP de reputação e auditoria independente
│   ├── reputacao_cliente.go          # Menus CLI de reputação e auditoria (passageiro e motorista)
│   └── ledger_rede.go                # Roteamento financeiro via Consenso BFT descentralizado
├── motorista/mainmotorista.go        # Cliente CLI do motorista
├── passageiro/mainpassageiro.go      # Cliente CLI do passageiro
├── simulador/mainsimulador.go        # Simulador real end-to-end contra os 4 contêineres Docker
├── cmd/
│   ├── configurar-ledger/main.go     # Gera identidades das 4 empresas e atualiza .env / ledger.env
│   └── ledger/main.go                # Utilitário CLI auxiliar de ledger
├── testes/
│   ├── concorrencia_test.go          # Suíte de 8 testes do Problema 2 (Test1 a Test8)
│   └── blockchain_integracao_test.go # Suíte unificada de 12 testes do Problema 3 (Test9 a Test20)
├── Dockerfile
├── docker-compose.yml                # Orquestração das 4 empresas em contêineres isolados
├── .env / ledger.env                 # Configuração de IPs, emissores e validadores do consórcio
└── README.md
```

---

## 4. Endpoints REST da Blockchain e Auditoria

Além das rotas originais do consórcio (`/api/heartbeat`, `/api/caronas`, `/api/2pc/*`, `/api/reservas/*`), cada nó expõe:

| Método e Rota | Descrição |
| :--- | :--- |
| `GET /api/blockchain/identidade` | Retorna `validador_id`, `endereco`, `chave_publica`, `altura`, `hash_topo` e `quorum_minimo` |
| `POST /api/blockchain/propor` | Recebe um bloco candidato, valida estrutura/estado e retorna `VotoValidador` assinado |
| `POST /api/blockchain/confirmar` | Recebe bloco com quórum de votos, revalida assinaturas e grava em disco |
| `GET /api/blockchain/cadeia` | Retorna a cadeia completa de blocos para sincronização e auditoria |
| `GET /api/blockchain/estado` | Retorna snapshot derivado (`saldos`, `nonces`, `escrows`, `reputacao`, `raiz_estado`) |
| `GET /api/blockchain/auditoria/usuario?endereco=VJ-...` | Auditoria independente de saldo, reputação e histórico de um usuário |
| `GET /api/blockchain/auditoria/itinerario?reserva_id=RES-...` | Auditoria independente de escrow, pagamentos, cancelamentos e ocorrências de um itinerário |

---

## 5. Como Executar a Rede e as Empresas

### Pré-requisitos
- **Go 1.22+**
- **Docker e Docker Compose**

### Passo 1: Gerar as identidades das 4 empresas (`.env` e `ledger.env`)
Na raiz do repositório, execute:
```powershell
go run ./cmd/configurar-ledger
```
Este comando cria (ou carrega) `dados/empresaA..D/validador_key.json` e atualiza automaticamente `VJ_EMISSORES` e `VJ_VALIDADORES` em `.env` e `ledger.env`.

### Passo 2A: Subir os 4 contêineres no mesmo computador (Docker Compose)
No arquivo `.env`, defina os hosts internos do Docker (ou comente as linhas `IP_*`):
```env
IP_A=empresaA
IP_B=empresaB
IP_C=empresaC
IP_D=empresaD
```
Em seguida, suba a rede:
```powershell
docker compose up --build -d
```
Portas expostas:
- **empresaA**: TCP `localhost:8081` | HTTP `http://localhost:9081`
- **empresaB**: TCP `localhost:8082` | HTTP `http://localhost:9082`
- **empresaC**: TCP `localhost:8083` | HTTP `http://localhost:9083`
- **empresaD**: TCP `localhost:8084` | HTTP `http://localhost:9084`

### Passo 2B: Subir em 4 computadores distintos no laboratório (1 contêiner por máquina)
1. Copie o mesmo bloco `VJ_EMISSORES` e `VJ_VALIDADORES` (gerado em `ledger.env`) e a pasta `dados/<empresa>/validador_key.json` correspondente para cada computador.
2. Em cada computador, ajuste `IP_A`, `IP_B`, `IP_C` e `IP_D` no `.env` com os IPs reais da rede local do laboratório.
3. Suba apenas o contêiner daquela máquina:
```powershell
# PC 1:
docker compose up --build empresaA
# PC 2:
docker compose up --build empresaB
# PC 3:
docker compose up --build empresaC
# PC 4:
docker compose up --build empresaD
```
*(No Windows, libere as portas correspondentes no Firewall caso outro computador receba `i/o timeout`.)*

### Passo 3: Conectar os clientes (Motorista e Passageiro)
```powershell
# Motorista na Empresa A
go run motorista/mainmotorista.go -server localhost:8081

# Passageiro na Empresa D
go run passageiro/mainpassageiro.go -server localhost:8084
```
Nos menus de ambos os clientes estão disponíveis:
- Carteira de Tokens (saldo, recarga, transferência assinada);
- Reserva atômica com bloqueio em *escrow*, cancelamento (com regras na rede) e conclusão de viagem (*split* atômico);
- Reputação Pública (avaliar viagem concluída, registrar ausência no embarque, denunciar);
- Auditoria Independente (consultar histórico completo de qualquer usuário ou itinerário).

---

## 6. Como Executar os Testes e o Simulador Real

### 6.1 Suíte Completa de Testes na pasta `testes/` (Problemas 2 e 3)
Executa os 8 testes de concorrência/2PC do Problema 2 (`Test1` a `Test8`) e os 12 testes unificados de Blockchain/BFT/TCP do Problema 3 (`Test9` a `Test20`):
```powershell
go test -count=1 ./testes -v
```

### 6.2 Simulador Real End-to-End contra os 4 Contêineres Docker
Com os 4 contêineres rodando (`docker compose up --build -d`), execute:
```powershell
go run simulador/mainsimulador.go
```
Para rodar apontando para 4 computadores distintos no laboratório:
```powershell
go run simulador/mainsimulador.go `
  -tcp=192.168.1.10:8081,192.168.1.11:8082,192.168.1.12:8083,192.168.1.13:8084 `
  -http=http://192.168.1.10:9081,http://192.168.1.11:9082,http://192.168.1.12:9083,http://192.168.1.13:9084
```
O simulador executa operações reais via TCP e HTTP nos 4 contêineres: cadastro com carteiras Ed25519, recarga de tokens, busca federada BFS inter-empresas (A+B+C pela D), reserva 2PC + *escrow*, conclusão com *split* atômico, bloqueio de avaliação falsa e gasto acima do saldo, cancelamento tardio (30%/70% + ocorrência), avaliações/denúncias e validação de convergência idêntica de `raiz_estado` nos 4 nós.

---

## 7. Autoria

Desenvolvido para a disciplina **TEC502 — Concorrência e Conectividade** (Universidade Estadual de Feira de Santana — UEFS).
