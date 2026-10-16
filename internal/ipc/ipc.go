package ipc

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

const ReloadConfig = "RELOAD_CONFIG"

func RunDir() string {
	if dir := os.Getenv("JENDRAL_RUN_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "jendral")
}
func SocketPath(id string) string { return filepath.Join(RunDir(), id+".sock") }
func Serve(id string, reload func() error, done <-chan struct{}) error {
	if err := os.MkdirAll(RunDir(), 0700); err != nil {
		return err
	}
	path := SocketPath(id)
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	defer listener.Close()
	go func() { <-done; listener.Close() }()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil
		}
		go func() {
			defer conn.Close()
			line, _ := bufio.NewReader(conn).ReadString('\n')
			if strings.TrimSpace(line) != ReloadConfig {
				fmt.Fprintln(conn, "INVALID")
				return
			}
			if err := reload(); err != nil {
				fmt.Fprintln(conn, "ERROR")
				return
			}
			fmt.Fprintln(conn, "OK")
		}()
	}
}
func Notify(id string) error {
	conn, err := net.Dial("unix", SocketPath(id))
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = fmt.Fprintln(conn, ReloadConfig); err != nil {
		return err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	if strings.TrimSpace(reply) != "OK" {
		return fmt.Errorf("config reload failed")
	}
	return nil
}
