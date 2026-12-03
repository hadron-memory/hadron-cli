package cmd

import (
	"strings"
	"testing"
)

// cli#3580 — hadron-server#5735's hostAlarmWindowSeconds (whole seconds,
// 300..86400, default 600; Int! on the read, Int omit-means-preserve on the
// write). Each test below names the mutant it kills.

func hostWindowMutation(calls []attnCall) (attnCall, bool) {
	for _, c := range calls {
		if c.Op == "TeamDeliverySettingsSet" {
			return c, true
		}
	}
	return attnCall{}, false
}

// Mutant: the flag is not registered or not wired into the input.
func TestHostAlarmWindowSendsValue3580(t *testing.T) {
	calls, out, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set", "--host-alarm-window-seconds", "900", "--json")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := hostWindowMutation(*calls)
	if !ok {
		t.Fatal("no settings mutation")
	}
	if c.Vars["hostAlarmWindowSeconds"] != float64(900) {
		t.Fatalf("value not sent: %v", c.Vars)
	}
	// Only its own variable beside the app ref.
	for k := range c.Vars {
		if k != "appRef" && k != "hostAlarmWindowSeconds" {
			t.Errorf("unexpected variable %q sent: %v", k, c.Vars)
		}
	}
	if !strings.Contains(out, `"hostAlarmWindowSeconds": 600`) {
		t.Errorf("--json must carry the server's value back: %s", out)
	}
}

// Mutant: the variable is sent when the flag is omitted (a null would clear).
func TestHostAlarmWindowOmittedNotSent3580(t *testing.T) {
	calls, _, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set", "--busy-delay-seconds", "700")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := hostWindowMutation(*calls)
	if !ok {
		t.Fatal("no settings mutation")
	}
	if _, present := c.Vars["hostAlarmWindowSeconds"]; present {
		t.Fatalf("omitted field sent: %v", c.Vars)
	}
}

// Mutant: the client range check is removed (or its bounds moved).
func TestHostAlarmWindowRangeRefusedBeforeAnyCall3580(t *testing.T) {
	for _, v := range []string{"299", "86401", "0", "-1", "1.5", "abc", "", "null"} {
		t.Run("refuse "+v, func(t *testing.T) {
			calls, _, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set", "--host-alarm-window-seconds", v)
			if err == nil || exitCodeFor(err) != 2 {
				t.Fatalf("%q must exit 2: %v", v, err)
			}
			if !strings.Contains(err.Error(), "300..86400") {
				t.Errorf("the refusal must quote the range 300..86400: %v", err)
			}
			if _, ok := hostWindowMutation(*calls); ok {
				t.Fatal("an out-of-range value reached the server")
			}
		})
	}
	for _, v := range []string{"300", "86400"} {
		t.Run("accept "+v, func(t *testing.T) {
			calls, _, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set", "--host-alarm-window-seconds", v)
			if err != nil {
				t.Fatal(err)
			}
			if c, ok := hostWindowMutation(*calls); !ok || c.Vars["hostAlarmWindowSeconds"] == nil {
				t.Fatalf("%s not sent: %v", v, c.Vars)
			}
		})
	}
}

// Mutant: the setting is missing from the get text, the set text or --json.
func TestHostAlarmWindowShownInReads3580(t *testing.T) {
	for _, verb := range []string{"get", "set"} {
		t.Run(verb+" text", func(t *testing.T) {
			_, out, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", verb)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "host alarm window") || !strings.Contains(out, "600 s") {
				t.Errorf("text read lacks the host alarm window: %s", out)
			}
		})
		t.Run(verb+" json", func(t *testing.T) {
			_, out, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", verb, "--json")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, `"hostAlarmWindowSeconds": 600`) {
				t.Errorf("--json lacks hostAlarmWindowSeconds as an int: %s", out)
			}
		})
	}
}

// Mutant: passing only the new flag is read as "no fields supplied", or the
// "updated" receipt does not count it.
func TestHostAlarmWindowCountsAsAField3580(t *testing.T) {
	_, out, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set", "--host-alarm-window-seconds", "900")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Delivery settings updated.") || strings.Contains(out, "No setting fields supplied") {
		t.Errorf("a host-window-only set must read as an update: %s", out)
	}
	_, out, err = runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "No setting fields supplied") {
		t.Errorf("an empty set keeps its readback line: %s", out)
	}
}

// Mutant: the sibling flag changes. --dark-alarm-window-seconds alone sends only
// its own variable.
func TestDarkAlarmWindowUnaffectedByHostWindow3580(t *testing.T) {
	calls, _, err := runTeamTask(t, deliveryResponses(), "team", "delivery-settings", "set", "--dark-alarm-window-seconds", "3600")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := hostWindowMutation(*calls)
	if !ok {
		t.Fatal("no settings mutation")
	}
	if c.Vars["darkAlarmWindowSeconds"] != float64(3600) {
		t.Fatalf("dark window not sent: %v", c.Vars)
	}
	if _, present := c.Vars["hostAlarmWindowSeconds"]; present {
		t.Fatalf("host window sent for a dark-only set: %v", c.Vars)
	}
}
