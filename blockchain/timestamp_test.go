package blockchain

import (
	"testing"
	"time"
)

func TestTimestampProposta(t *testing.T) {
	agora := time.Unix(TimestampGenesis+1000, 0)
	for _, caso := range []struct {
		delta  int64
		valido bool
	}{{-31, false}, {-30, true}, {0, true}, {30, true}, {31, false}} {
		b := Bloco{Indice: 1, Timestamp: agora.Unix() + caso.delta}
		if (b.ValidarTimestampProposta(agora) == nil) != caso.valido {
			t.Errorf("delta %d: resultado inesperado", caso.delta)
		}
	}
}

func TestTimestampEstrutura(t *testing.T) {
	genesis := CriarBlocoGenesis()
	carteira := GerarCarteiraDeterministica("teste-timestamp")
	anterior, err := NovoBloco(genesis, nil, "A", carteira, TimestampGenesis+100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NovoBloco(anterior, nil, "A", carteira, anterior.Timestamp-1); err == nil {
		t.Fatal("timestamp regressivo aceito")
	}
	b, err := NovoBloco(anterior, nil, "A", carteira, anterior.Timestamp)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ValidarEstrutura(&anterior); err != nil {
		t.Fatalf("bloco histórico válido rejeitado: %v", err)
	}
	b.Timestamp = anterior.Timestamp - 1
	if err := b.ValidarEstrutura(&anterior); err == nil {
		t.Fatal("regressão aceita")
	}
	futuro, err := NovoBloco(anterior, nil, "A", carteira, time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if err := futuro.ValidarEstrutura(&anterior); err == nil {
		t.Fatal("bloco futuro aceito")
	}
}
