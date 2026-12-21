package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vshulcz/deja-vu/internal/proc"
	"github.com/vshulcz/deja-vu/internal/tui"
	"github.com/vshulcz/deja-vu/internal/vault"
)

var (
	vaultPromptFile   = func() *os.File { return os.Stdin }
	vaultPromptInput  io.Reader
	vaultPromptOutput io.Writer
	vaultDisableEcho  = tui.DisableEcho
	initFlags         = []string{"--encrypted", "--passphrase-stdin", "--auto-lock"}
	lockFlags         = []string{"--passphrase-stdin"}
	unlockFlags       = []string{"--passphrase-stdin"}
)

func cmdInit(dir string, args []string) error {
	args = splitKnownValueFlags(args, "--auto-lock")
	encrypted := false
	passStdin := false
	var autoLock time.Duration
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--encrypted":
			encrypted = true
		case "--passphrase-stdin":
			passStdin = true
		case "--auto-lock":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("init: --auto-lock needs a duration (for example 30m)")
			}
			i++
			d, err := parseDur(args[i])
			if err != nil || d < 0 {
				return fmt.Errorf("init: invalid --auto-lock duration %q", args[i])
			}
			autoLock = d
		default:
			if strings.HasPrefix(args[i], "-") {
				return unknownFlag("init", args[i], initFlags)
			}
			return fmt.Errorf("init: unexpected argument %q", args[i])
		}
	}
	if !encrypted {
		return errors.New("init: pass --encrypted to initialize encrypted storage")
	}
	pass, err := readVaultPassphraseWithConfirm(passStdin, true, true)
	if err != nil {
		return err
	}
	backend, err := vault.Init(dir, pass, autoLock)
	if err != nil {
		return err
	}
	// Seal the derived index now. Init only encrypts notes and snapshot
	// digests in place; without this the session index (past prompts) sits in
	// plaintext until someone remembers to run `deja lock`.
	if err := vault.Lock(dir, pass); err != nil {
		return fmt.Errorf("init: sealed store setup failed: %w", err)
	}
	fmt.Fprintf(os.Stdout, "deja: initialized encrypted memory (backend: %s, sealed: yes, config: %s)\n", backend, vault.ConfigPath())
	fmt.Fprintln(os.Stdout, "deja: memory store is locked — run `deja unlock` before use")
	return nil
}

func cmdLock(dir string, args []string) error {
	passStdin := false
	for _, a := range args {
		switch a {
		case "--passphrase-stdin":
			passStdin = true
		default:
			if strings.HasPrefix(a, "-") {
				return unknownFlag("lock", a, lockFlags)
			}
			return fmt.Errorf("lock: unexpected argument %q", a)
		}
	}
	var pass string
	if passStdin {
		var err error
		pass, err = readVaultPassphrase(true, true)
		if err != nil {
			return err
		}
	} else {
		pass = os.Getenv(vault.EnvVaultPassphrase)
	}
	if err := vault.Lock(dir, pass); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "deja: memory store locked")
	return nil
}

func cmdUnlock(dir string, args []string) error {
	passStdin := false
	for _, a := range args {
		switch a {
		case "--passphrase-stdin":
			passStdin = true
		default:
			if strings.HasPrefix(a, "-") {
				return unknownFlag("unlock", a, unlockFlags)
			}
			return fmt.Errorf("unlock: unexpected argument %q", a)
		}
	}
	pass, err := readVaultPassphrase(passStdin, true)
	if err != nil {
		return err
	}
	if err := vault.Unlock(dir, pass); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "deja: memory store unlocked")
	return nil
}

func readVaultPassphrase(fromStdin, required bool) (string, error) {
	return readVaultPassphraseWithConfirm(fromStdin, required, false)
}

func readVaultPassphraseWithConfirm(fromStdin, required, confirm bool) (string, error) {
	inFile := vaultPromptFile()
	in := vaultPromptInput
	if in == nil {
		if inFile != nil {
			in = inFile
		} else {
			in = os.Stdin
		}
	}
	out := vaultPromptOutput
	if out == nil {
		out = os.Stderr
	}
	if fromStdin {
		pass, err := readPassphraseLine(in)
		if err != nil {
			return "", err
		}
		if required && pass == "" {
			return "", errors.New("empty passphrase")
		}
		return pass, nil
	}
	if p := os.Getenv(vault.EnvVaultPassphrase); p != "" {
		return p, nil
	}
	if inFile != nil {
		if fi, err := inFile.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			// Piped non-TTY without --passphrase-stdin stays explicit unless env is set.
			if !required {
				return "", nil
			}
			return "", errors.New("passphrase required — pass --passphrase-stdin or set " + vault.EnvVaultPassphrase)
		}
	}
	pass, err := readHiddenVaultLine(inFile, in, out, "Vault passphrase: ")
	if err != nil {
		return "", err
	}
	if required && pass == "" {
		return "", errors.New("empty passphrase")
	}
	if confirm {
		again, err := readHiddenVaultLine(inFile, in, out, "Confirm vault passphrase: ")
		if err != nil {
			return "", err
		}
		if again != pass {
			return "", errors.New("vault passphrases do not match")
		}
	}
	return pass, nil
}

func readHiddenVaultLine(inFile *os.File, in io.Reader, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	restore, hidden := vaultDisableEcho(inFile)
	if restore == nil {
		restore = func() {}
	}
	releaseGraceful := proc.HoldGracefulShutdown()
	defer releaseGraceful()
	done := make(chan struct{})
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	var wg sync.WaitGroup
	wg.Go(func() {
		select {
		case sig := <-sigCh:
			proc.CancelManaged()
			restore()
			if hidden {
				if f, ok := out.(*os.File); ok {
					_, _ = f.WriteString("\n")
				}
			}
			signal.Stop(sigCh)
			signal.Reset(sig)
			if p, perr := os.FindProcess(os.Getpid()); perr == nil {
				_ = p.Signal(sig)
			}
		case <-done:
		}
	})
	defer func() {
		signal.Stop(sigCh)
		close(done)
		wg.Wait()
		restore()
	}()
	pass, err := readPassphraseLine(in)
	if hidden {
		fmt.Fprintln(out)
	}
	return pass, err
}

func readPassphraseLine(r io.Reader) (string, error) {
	var buf [1]byte
	var line []byte
	for {
		n, err := r.Read(buf[:])
		if n > 0 {
			if buf[0] == '\n' {
				break
			}
			line = append(line, buf[0])
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
	}
	return strings.TrimRight(string(line), "\r\n"), nil
}
