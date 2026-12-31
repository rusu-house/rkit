package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
)

// Use the system terminal utility, never one found in the project or on PATH.
func stty(f *os.File, args ...string) (string, error) {
	cmd := exec.Command("/bin/stty", args...)
	cmd.Stdin = f
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
func terminal(f *os.File) bool {
	_, err := stty(f, "-g")
	return err == nil
}

func interact(m *menu) (action menuAction, err error) {
	saved, err := stty(os.Stdin, "-g")
	if err != nil {
		return menuCancel, err
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGTSTP)
	defer signal.Stop(stop)
	defer func() {
		fmt.Print("\033[?2004l\033[?25h\033[?1049l")
		if _, restore := stty(os.Stdin, saved); restore != nil {
			action, err = menuCancel, errors.New("端末を復元できませんでした。stty sane を実行してください")
		}
	}()
	// Time out every 100ms to handle termination without a blocked reader.
	if _, err := stty(os.Stdin, "-icanon", "-echo", "-isig", "-ixon", "min", "0", "time", "1"); err != nil {
		return menuCancel, err
	}
	fmt.Print("\033[?1049h\033[?25l\033[?2004h")
	var input keyReader
	fd := int(os.Stdin.Fd())
	for dirty := true; ; {
		if dirty {
			if _, err := fmt.Print("\033[H\033[2J" + m.render()); err != nil {
				return menuCancel, err
			}
			dirty = false
		}
		select {
		case <-stop:
			return menuCancel, nil
		default:
		}
		var b [1]byte
		n, err := syscall.Read(fd, b[:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return menuCancel, err
		}
		if n == 0 {
			continue
		}
		if key := input.read(b[0]); key != 0 {
			if action := m.key(key); action != menuContinue {
				return action, nil
			}
			dirty = true
		}
	}
}

// Decode arrows and ignore pasted text, including confirmation keystrokes.
type keyReader struct {
	escape string
	paste  bool
}

func (r *keyReader) read(b byte) byte {
	if b == 3 {
		return b
	}
	if b == 27 {
		r.escape = "\033"
		return 0
	}
	if r.escape != "" {
		r.escape += string(b)
		if r.escape == "\033[" || r.escape == "\033O" || len(r.escape) < 12 && b >= '0' && b <= '9' {
			return 0
		}
		code := r.escape
		r.escape = ""
		if code == "\033[200~" {
			r.paste = true
		}
		if code == "\033[201~" {
			r.paste = false
		}
		if !r.paste {
			switch code {
			case "\033[A", "\033OA":
				return 'k'
			case "\033[B", "\033OB":
				return 'j'
			case "\033[C", "\033OC":
				return 'l'
			case "\033[D", "\033OD":
				return 'h'
			}
		}
		return 0
	}
	if r.paste {
		return 0
	}
	return b
}
