package main

import (
	"testing"

	"ompig-slim/internal/appinit"
)

func TestBrokerStartupSkipsNonInteractiveFastPaths(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
	}{
		{name: "version", args: []string{"--version"}},
		{name: "offline", args: []string{"--offline", "--no-session"}},
		{name: "diagnose", args: []string{"diagnose"}},
		{name: "help", args: []string{"--help"}},
		{name: "durable status", args: []string{"durable", "status", "--state", "/unused"}},
		{name: "durable enable", args: []string{"durable", "enable", "--state", "/unused"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if appinit.BrokerStartupNeeded(test.args) {
				t.Fatalf("broker startup enabled for %v", test.args)
			}
		})
	}
	if !appinit.BrokerStartupNeeded([]string{"--no-session"}) {
		t.Fatal("normal session skipped broker startup")
	}
	for _, args := range [][]string{{"durable", "run"}, {"durable", "resume"}} {
		if !appinit.BrokerStartupNeeded(args) {
			t.Fatalf("executable durable command %v skipped broker startup", args)
		}
	}
	if appinit.BrokerStartupNeeded([]string{"durable"}) {
		t.Fatal("bare durable enabled broker startup")
	}
	if !appinit.DurableRunsWork([]string{"durable", "run"}) || appinit.DurableRunsWork([]string{"durable", "status"}) {
		t.Fatal("DurableRunsWork misclassifies durable subcommands")
	}
	for _, args := range [][]string{{"--name", "run"}, {"run"}} {
		if appinit.DurableRunsWork(args) {
			t.Fatalf("non-durable invocation %v classified as durable work", args)
		}
	}
}

func TestArtifactMaintenanceSkipsStartupFastPaths(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"--help"}, {"durable", "status"}, {"durable"}} {
		if appinit.ArtifactMaintenanceNeeded(args) {
			t.Fatalf("artifact maintenance enabled for %v", args)
		}
	}
	for _, args := range [][]string{{"--no-session"}, {"durable", "run"}} {
		if !appinit.ArtifactMaintenanceNeeded(args) {
			t.Fatalf("artifact maintenance skipped for %v", args)
		}
	}
}
