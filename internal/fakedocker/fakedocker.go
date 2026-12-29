// Package fakedocker stands in for the docker binary in tests. It appends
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
package fakedocker

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// Main runs the fake with the given arguments and returns its exit code.
func Main(args []string) int {
	if len(args) == 1 && args[0] == testguard.FakeFlag {
		fmt.Println(testguard.FakeHandshake)
		return 0
	}
	if path := os.Getenv("FAKEDOCKER_LOG"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			line, _ := json.Marshal(map[string]any{"args": args})
			fmt.Fprintf(f, "%s\n", line)
			f.Close()
		}
	}
	if len(args) == 0 {
		return 1
	}
	if fail := os.Getenv("FAKEDOCKER_FAIL"); fail != "" && fail == args[0] {
		fmt.Fprintf(os.Stderr, "Error: fake failure of %s\n", fail)
		return 1
	}
	switch args[0] {
	case "image":
		if len(args) > 1 && args[1] == "inspect" {
			tag := args[len(args)-1]
			imgs := os.Getenv("FAKEDOCKER_IMAGES")
			if imgs == "all" {
				return 0
			}
			for _, i := range strings.Split(imgs, ",") {
				if i == tag {
					return 0
				}
			}
			fmt.Fprintf(os.Stderr, "Error: No such image: %s\n", tag)
			return 1
		}
	case "run":
		fmt.Print(os.Getenv("FAKEDOCKER_RUN_STDOUT"))
		code, _ := strconv.Atoi(os.Getenv("FAKEDOCKER_RUN_EXIT"))
		return code
	case "inspect":
		if s := os.Getenv("FAKEDOCKER_INSPECT"); s != "" {
			fmt.Println(s)
			return 0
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
	return 0
}
