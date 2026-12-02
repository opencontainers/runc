package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"
)

var psCommand = &cli.Command{
	Name:      "ps",
	Usage:     "ps displays the processes running inside a container",
	ArgsUsage: `<container-id> [ps options]`,
	// Stop parsing flags after the first positional argument (the container ID).
	// This allows passing flags like -aux to the underlying ps command.
	StopOnNthArg: new(1),
	// Disable comma as separator for slice flags.
	DisableSliceFlagSeparator: true,
	Flags: []cli.Flag{
		&cli.StringFlag{
			Name:    "format",
			Aliases: []string{"f"},
			Value:   "table",
			Usage:   `select one of: ` + formatOptions,
		},
	},
	Action: func(_ context.Context, cmd *cli.Command) error {
		if err := checkArgs(cmd, 1, minArgs); err != nil {
			return err
		}

		container, err := getContainer(cmd)
		if err != nil {
			return err
		}

		pids, err := container.Processes()
		if err != nil {
			maybeLogCgroupWarning("ps", err)
			return err
		}

		switch cmd.String("format") {
		case "table":
		case "json":
			return json.NewEncoder(os.Stdout).Encode(pids)
		default:
			return errors.New("invalid format option")
		}

		// [1:] is to remove command name, ex:
		// cmd.Args(): [container_id ps_arg1 ps_arg2 ...]
		// psArgs:         [ps_arg1 ps_arg2 ...]
		//
		psArgs := cmd.Args().Slice()[1:]
		if len(psArgs) == 0 {
			psArgs = []string{"-ef"}
		}

		// The output of ps describes every process on the host, and its size
		// is controlled by those processes (procps-ng ps truncates each line
		// to 128 KiB, other implementations may not), so filter it while
		// reading instead of keeping all of it in memory.
		cmdExec := exec.Command("ps", psArgs...)
		cmdExec.Stderr = os.Stderr
		stdout, err := cmdExec.StdoutPipe()
		if err != nil {
			return err
		}
		if err := cmdExec.Start(); err != nil {
			return err
		}
		filterErr := filterPsOutput(os.Stdout, stdout, pids)
		// Read the rest of the output (if any) to let ps finish, as its own
		// error takes precedence.
		_, _ = io.Copy(io.Discard, stdout)
		if err := cmdExec.Wait(); err != nil {
			return fmt.Errorf("ps: %w", err)
		}
		return filterErr
	},
}

// filterPsOutput copies the title line of ps output from r to w, followed by
// those lines that describe one of the given pids. The input is processed
// line by line, so that no more than one line is held in memory.
func filterPsOutput(w io.Writer, r io.Reader, pids []int) error {
	// Not bufio.Scanner, as it fails on lines longer than its buffer.
	br := bufio.NewReader(r)

	title, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	title = strings.TrimSuffix(title, "\n")
	pidIndex, err := getPidIndex(title)
	if err != nil {
		return err
	}
	fmt.Fprintln(w, title)

	for {
		line, readErr := br.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}

		// The last line may come together with io.EOF.
		line = strings.TrimSuffix(line, "\n")
		if len(line) != 0 {
			var pidField string
			i := 0
			for f := range strings.FieldsSeq(line) {
				if i == pidIndex {
					pidField = f
					break
				}
				i++
			}
			if pidField == "" {
				return errors.New("couldn't find PID field in ps output line")
			}
			p, err := strconv.Atoi(pidField)
			if err != nil {
				return fmt.Errorf("unable to parse pid: %w", err)
			}

			if slices.Contains(pids, p) {
				fmt.Fprintln(w, line)
			}
		}

		if readErr != nil {
			return nil
		}
	}
}

func getPidIndex(title string) (int, error) {
	titles := strings.Fields(title)

	pidIndex := -1
	for i, name := range titles {
		if name == "PID" {
			return i, nil
		}
	}

	return pidIndex, errors.New("couldn't find PID field in ps output")
}
