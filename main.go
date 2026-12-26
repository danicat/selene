// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/danicat/selene/internal/runner"
)

var version = "dev"

const (
	GOMUTATION      = "GOMUTATION"
	mutationDirPerm = 0o700
)

func ensureMutationDir(mutationDir string) (string, func(), error) {
	if mutationDir == "" {
		mutationDir = os.Getenv(GOMUTATION)
	}
	if mutationDir == "" {
		tmpDir, err := os.MkdirTemp("", "mutation")
		if err != nil {
			return "", nil, err
		}
		return tmpDir, func() { _ = os.RemoveAll(tmpDir) }, nil
	}
	if err := os.MkdirAll(mutationDir, mutationDirPerm); err != nil {
		return "", nil, fmt.Errorf("failed to create mutation directory: %w", err)
	}
	return mutationDir, func() {}, nil
}

func usage() {
	fmt.Printf("Selene %s - Fast, Database-Driven Mutation Testing for Go\n\n", version)
	fmt.Println("Usage:\n  selene [flags] file.go [file2.go ...]")
	fmt.Println("\nFlags:")
	flag.PrintDefaults()
}

func main() {
	var showVersion bool
	var verbose bool
	var mutationDir string
	var workers int
	var seed int64
	var shuffle bool
	var timeout time.Duration
	var jsonOut bool
	var dbPath string
	var timebox time.Duration

	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.BoolVar(&verbose, "v", false, "Enable verbose output")
	flag.StringVar(&mutationDir, "output", "", "Directory to store mutated files (default: temporary dir)")
	flag.IntVar(&workers, "workers", 0, "Number of parallel workers (default: NumCPU)")
	flag.Int64Var(&seed, "seed", 0, "Seed for randomization (default: random)")
	flag.BoolVar(&shuffle, "shuffle", false, "Enable randomization of file processing order")
	flag.DurationVar(&timeout, "timeout", 10*time.Second, "Maximum time allowed for a single test run")
	flag.BoolVar(&jsonOut, "json", false, "Output results in JSON format")
	flag.StringVar(&dbPath, "db", "", "Path to SQLite database to store mutation outcomes and test metrics")
	flag.DurationVar(&timebox, "timebox", 0, "Total duration time for mutation testing to run (e.g. 5m, 30s)")
	flag.Parse()

	if showVersion {
		fmt.Printf("selene %s\n", version)
		return
	}

	if !verbose {
		log.SetOutput(io.Discard)
	}

	if flag.NArg() < 1 {
		usage()
		os.Exit(1)
	}

	if timebox < 0 {
		fmt.Fprintf(os.Stderr, "invalid value for flag -timebox: duration must be positive\n")
		os.Exit(2)
	}

	// Setup mutation directory
	mutationDir, cleanupMutationDir, err := ensureMutationDir(mutationDir)
	if err != nil {
		log.Fatalln(err)
	}
	defer cleanupMutationDir()
	if verbose {
		log.Printf("mutation directory: %s", mutationDir)
	}

	patterns := flag.Args()

	config := runner.Config{
		Verbose:     verbose,
		MutationDir: mutationDir,
		Mutators:    runner.DefaultMutators(),
		Workers:     workers,
		Seed:        seed,
		Shuffle:     shuffle,
		Timeout:     timeout,
		DBPath:      dbPath,
		Timebox:     timebox,
	}

	report, err := runner.Run(patterns, config)
	if err != nil {
		log.Fatalf("error running mutations: %s", err)
	}

	var stats runner.TestStats
	if report.Stats != nil {
		stats = *report.Stats
	} else {
		var discoveredTests []string
		if !report.TimeboxExpired {
			targets, _, err := runner.ResolveTargets(patterns)
			if err == nil {
				for _, target := range targets {
					tests, err := runner.DiscoverTests(target.Dir)
					if err == nil {
						discoveredTests = append(discoveredTests, tests...)
					}
				}
			}
		}
		for t := range report.ExecutedTests {
			discoveredTests = append(discoveredTests, t)
		}
		stats = runner.CalculateTestStats(discoveredTests, report.TestKills)
	}

	if jsonOut {
		data, err := runner.FormatJSONReport(report, stats, verbose)
		if err != nil {
			log.Fatalf("error formatting json report: %s", err)
		}
		fmt.Println(string(data))
	} else {
		runner.PrintHumanReport(os.Stdout, report, stats, verbose)
	}
}
