// Command fakedocker stands in for the docker binary in tests. It appends
// each call as a JSON line to $FAKEDOCKER_LOG and answers from environment
// variables:
//
//	FAKEDOCKER_IMAGES      comma-separated existing image tags, or "all"
//	FAKEDOCKER_RUN_EXIT    exit code of `docker run` (default 0)
//	FAKEDOCKER_RUN_STDOUT  text printed by `docker run`
//	FAKEDOCKER_INSPECT     JSON printed by `docker inspect`
//	FAKEDOCKER_PS          lines printed by `docker ps`
//	FAKEDOCKER_VOLUMES     lines printed by `docker volume ls`
//	FAKEDOCKER_FAIL        a subcommand that exits 1 with an error message
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func main() {
	args := os.Args[1:]
	if path := os.Getenv("FAKEDOCKER_LOG"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			line, _ := json.Marshal(map[string]any{"args": args})
			fmt.Fprintf(f, "%s\n", line)
			f.Close()
		}
	}
	if len(args) == 0 {
		os.Exit(1)
	}
	if fail := os.Getenv("FAKEDOCKER_FAIL"); fail != "" && fail == args[0] {
		fmt.Fprintf(os.Stderr, "Error: fake failure of %s\n", fail)
		os.Exit(1)
	}
	switch args[0] {
	case "image":
		if len(args) > 1 && args[1] == "inspect" {
			tag := args[len(args)-1]
			imgs := os.Getenv("FAKEDOCKER_IMAGES")
			if imgs == "all" {
				return
			}
			for _, i := range strings.Split(imgs, ",") {
				if i == tag {
					return
				}
			}
			fmt.Fprintf(os.Stderr, "Error: No such image: %s\n", tag)
			os.Exit(1)
		}
	case "run":
		fmt.Print(os.Getenv("FAKEDOCKER_RUN_STDOUT"))
		code, _ := strconv.Atoi(os.Getenv("FAKEDOCKER_RUN_EXIT"))
		os.Exit(code)
	case "inspect":
		if s := os.Getenv("FAKEDOCKER_INSPECT"); s != "" {
			fmt.Println(s)
			return
		}
		code, _ := strconv.Atoi(os.Getenv("FAKEDOCKER_RUN_EXIT"))
		fmt.Printf(`{"Status":"exited","Running":false,"ExitCode":%d,"OOMKilled":false,"Error":"","FinishedAt":"2026-12-27T10:00:00Z"}`+"\n", code)
	case "ps":
		fmt.Print(os.Getenv("FAKEDOCKER_PS"))
	case "volume":
		if len(args) > 1 && args[1] == "ls" {
			fmt.Print(os.Getenv("FAKEDOCKER_VOLUMES"))
		}
	}
}
