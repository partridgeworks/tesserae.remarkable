//go:build linux

// Command tesserae-drive runs the backend headless, playing AppLoad's side of
// the socket, and prints every message it sends. Useful on the tablet itself
// for testing pairing, polling and sleep without the QML frontend:
//
//	tesserae-drive -backend /home/root/xovi/exthome/appload/tesserae-remarkable/backend/entry -duration 10m
//
// Lines typed on stdin are forwarded as messages: "4" refreshes, "18 {"code":"123456"}" pairs.
package main

import (
	"bufio"
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func main() {
	backend := flag.String("backend", "", "path to the backend binary")
	duration := flag.Duration("duration", 5*time.Minute, "how long to run before terminating the backend")
	flag.Parse()
	if *backend == "" {
		log.Fatal("-backend is required")
	}
	dir, err := os.MkdirTemp("", "tesserae-drive-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "appload.sock")
	ln, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: sock, Net: "unixpacket"})
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	cmd := exec.Command(*backend, sock)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	conn, err := ln.AcceptUnix()
	if err != nil {
		log.Fatal(err)
	}
	send := func(typ uint32, contents string) {
		h := make([]byte, 8)
		binary.LittleEndian.PutUint32(h[:4], typ)
		binary.LittleEndian.PutUint32(h[4:], uint32(len(contents)))
		_, _ = conn.Write(h)
		_, _ = conn.Write([]byte(contents))
	}
	send(1, "")
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			typ, rest, _ := strings.Cut(line, " ")
			n, err := strconv.Atoi(typ)
			if err != nil {
				fmt.Println("expected: TYPE [json]")
				continue
			}
			send(uint32(n), rest)
		}
	}()
	go func() {
		for {
			h := make([]byte, 8)
			n, _, err := conn.ReadFromUnix(h)
			if err != nil || n != 8 {
				if err != io.EOF {
					log.Printf("read: %v", err)
				}
				return
			}
			typ := binary.LittleEndian.Uint32(h[:4])
			length := binary.LittleEndian.Uint32(h[4:])
			b := make([]byte, max(int(length), 1))
			n, _, err = conn.ReadFromUnix(b)
			if err != nil && length != 0 {
				log.Printf("read payload: %v", err)
				return
			}
			payload := string(b[:min(n, int(length))])
			if len(payload) > 900 {
				payload = payload[:900] + "…"
			}
			fmt.Printf("%s  <- %d %s\n", time.Now().Format("15:04:05"), typ, payload)
		}
	}()
	time.Sleep(*duration)
	send(0xffffffff, "")
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
	}
}
