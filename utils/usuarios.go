package utils

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// PBKDF2-HMAC-SHA256 com salt aleatório e 600 mil iterações, sem dependência externa.
func derivarSenha(senha string, salt []byte) []byte {
	mac := hmac.New(sha256.New, []byte(senha))
	mac.Write(salt)
	mac.Write([]byte{0, 0, 0, 1})
	u := mac.Sum(nil)
	resultado := append([]byte(nil), u...)
	for i := 1; i < 600000; i++ {
		mac.Reset()
		mac.Write(u)
		u = mac.Sum(u[:0])
		for j := range resultado {
			resultado[j] ^= u[j]
		}
	}
	return resultado
}
func gerarHashSenha(senha string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	return "pbkdf2-sha256$600000$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(derivarSenha(senha, salt)), nil
}
func verificarHashSenha(senha, hash string) bool {
	p := strings.Split(hash, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" || p[1] != "600000" {
		return false
	}
	salt, e := hex.DecodeString(p[2])
	esperado, e2 := hex.DecodeString(p[3])
	if e != nil || e2 != nil || len(salt) != 16 || len(esperado) != 32 {
		return false
	}
	return subtle.ConstantTimeCompare(derivarSenha(senha, salt), esperado) == 1
}
func salvarUsuarios(usuarios []Usuario) error { return gravarJSONDuravel(ArquivoUsuarios, usuarios) }
func carregarUsuariosProtegidos() ([]Usuario, error) {
	dados, err := os.ReadFile(ArquivoUsuarios)
	if os.IsNotExist(err) {
		return []Usuario{}, nil
	}
	if err != nil {
		return nil, err
	}
	var usuarios []Usuario
	if err = json.Unmarshal(dados, &usuarios); err != nil {
		return nil, err
	}
	mudou := false
	for i := range usuarios {
		if usuarios[i].Senha != "" {
			if usuarios[i].SenhaHash == "" {
				usuarios[i].SenhaHash, err = gerarHashSenha(usuarios[i].Senha)
				if err != nil {
					return nil, err
				}
			}
			usuarios[i].Senha = ""
			mudou = true
		}
		if usuarios[i].SenhaHash == "" {
			return nil, fmt.Errorf("cadastro sem credencial válida: %s", usuarios[i].Email)
		}
	}
	if mudou {
		if err = salvarUsuarios(usuarios); err != nil {
			return nil, err
		}
	}
	return usuarios, nil
}
func usuarioPublico(u Usuario) *Usuario { u.Senha = ""; u.SenhaHash = ""; return &u }
