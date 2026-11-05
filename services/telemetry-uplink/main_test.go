package main

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestDefaultTopicIsMessages(t *testing.T) {
	cfg, _, err := parseFlags(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.topic != "messages" {
		t.Fatalf("default topic = %q, want messages", cfg.topic)
	}
}

func TestTopicWithWildcardIsInvalid(t *testing.T) {
	for _, topic := range []string{"messages/+", "#", "a/#", "+", ""} {
		cfg, _, err := parseFlags([]string{"-topic", topic})
		if err != nil {
			t.Fatalf("-topic %q: parse error %v", topic, err)
		}
		if err := cfg.validate(); err == nil {
			t.Errorf("-topic %q accepted, want validation error", topic)
		}
	}
	cfg, _, _ := parseFlags([]string{"-topic", "messages"})
	if err := cfg.validate(); err != nil {
		t.Errorf("-topic messages rejected: %v", err)
	}
}

// Wywolanie z -topic z wildcardem konczy proces kodem 2 (G10), bez laczenia sie z czymkolwiek.
func TestWildcardTopicExitsWithCode2(t *testing.T) {
	if os.Getenv("UPLINK_TEST_MAIN") == "1" {
		os.Args = []string{"telemetry-uplink", "-topic", "messages/#"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestWildcardTopicExitsWithCode2$")
	cmd.Env = append(os.Environ(), "UPLINK_TEST_MAIN=1")
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("exit = %v, want exit status 2", err)
	}
}
