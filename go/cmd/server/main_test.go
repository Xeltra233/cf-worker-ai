// Native server configuration tests.
package main

import "testing"

func TestListenAddress(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{name: "default", values: map[string]string{}, want: ":8080"},
		{name: "platform port", values: map[string]string{"PORT": "9000"}, want: ":9000"},
		{name: "explicit address wins", values: map[string]string{"LISTEN_ADDR": "127.0.0.1:8787", "PORT": "9000"}, want: "127.0.0.1:8787"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := listenAddress(func(name string) string { return test.values[name] })
			if got != test.want {
				t.Fatalf("listenAddress() = %q, want %q", got, test.want)
			}
		})
	}
}
