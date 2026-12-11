// Package proc avvia e ferma processi in un gruppo proprio e ne attende la disponibilità HTTP.
package proc

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type Proc struct {
	LogPath string
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
}

// Start esegue command con sh -c in dir, in un gruppo di processi proprio; stdout e stderr vanno in logPath.
func Start(ctx context.Context, dir, command string, env []string, logPath string) (*Proc, error) {
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return nil, err
	}
	p := &Proc{LogPath: logPath, cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		logFile.Close()
		close(p.done)
	}()
	return p, nil
}

// Done si chiude quando il processo principale è terminato.
func (p *Proc) Done() <-chan struct{} { return p.done }

// Err è l'esito di Wait; valido dopo Done.
func (p *Proc) Err() error { return p.err }

// Stop manda SIGTERM al gruppo e attende che sia vuoto; dopo 5 s manda SIGKILL.
func (p *Proc) Stop() error {
	pgid := -p.cmd.Process.Pid
	if err := syscall.Kill(pgid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pgid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pgid, syscall.SIGKILL)
		}
		time.Sleep(50 * time.Millisecond)
	}
	<-p.done
	return nil
}

// WaitHTTP interroga url finché risponde 200 o scade timeout (o ctx).
func WaitHTTP(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Timeout: time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s non risponde dopo %s: %w", url, timeout, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// WaitHTTP come WaitHTTP, ma se il processo termina prima si ferma subito: l'errore porta il suo esito e la coda del log.
func (p *Proc) WaitHTTP(ctx context.Context, url string, timeout time.Duration) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-p.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	err := WaitHTTP(ctx, url, timeout)
	if err == nil {
		return nil
	}
	select {
	case <-p.Done():
		out, _ := os.ReadFile(p.LogPath)
		if len(out) > 2000 {
			out = out[len(out)-2000:]
		}
		return fmt.Errorf("processo terminato: %v\n%s", p.Err(), strings.TrimSpace(string(out)))
	default:
		return err
	}
}
