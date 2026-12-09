//go:build !windows

package blockchain

import (
	"errors"
	"os"
	"syscall"
	"time"
)

func sincronizarDiretorio(dir string) error {
	var ultimoErr error
	for tentativa := 0; tentativa < 5; tentativa++ {
		f, err := os.Open(dir)
		if err != nil {
			ultimoErr = err
			if errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EACCES) {
				time.Sleep(time.Duration(15*(tentativa+1)) * time.Millisecond)
				continue
			}
			return err
		}
		err = f.Sync()
		_ = f.Close()
		if err == nil {
			return nil
		}
		// Bind-mounts do Docker Desktop (NTFS/9P/VirtioFS) podem não suportar fsync em diretórios.
		if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EOPNOTSUPP) {
			return nil
		}
		ultimoErr = err
		if errors.Is(err, syscall.EBUSY) {
			time.Sleep(time.Duration(15*(tentativa+1)) * time.Millisecond)
			continue
		}
		return err
	}
	return ultimoErr
}
