// Command lab is a local web page for testing strategies with the class agent
// tester: choose a strategy, its parameters, opponents and conditions, run it,
// and read the report. It drives the tester and never touches the game.
//
//	go run ./cmd/lab                       # http://127.0.0.1:8810
//	go run ./cmd/lab -dir ../fork/teams/group-5 -dir path/to/another
//
// Strategies are the folders under teams/ that hold an agent.go, any -dir
// folders, and those uploaded on the page. Runs are kept in .local/lab.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
)

type dirs []string

func (d *dirs) String() string     { return fmt.Sprint(*d) }
func (d *dirs) Set(v string) error { *d = append(*d, v); return nil }

func main() {
	port := flag.Int("port", 8810, "port to listen on, on this computer only")
	data := flag.String("data", filepath.Join(".local", "lab"), "folder for runs and uploaded strategies")
	var extra dirs
	flag.Var(&extra, "dir", "another strategy folder to list (repeatable)")
	flag.Parse()
	if _, err := os.Stat(filepath.Join("cmd", "agenttest", "main.go")); err != nil {
		log.Fatal("run this from the root of the repository")
	}
	lab, err := newLab(*data, extra)
	if err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Strategy Lab: http://%s\n", listener.Addr())
	log.Fatal(http.Serve(listener, lab.handler()))
}
