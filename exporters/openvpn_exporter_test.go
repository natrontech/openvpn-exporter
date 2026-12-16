package exporters

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	// Status file header (format version 2) of OpenVPN 2.5 and newer.
	header = "TITLE,OpenVPN 2.7.10\n" +
		"TIME,2026-12-16 16:15:06,1797437706\n" +
		"HEADER,CLIENT_LIST,Common Name,Real Address,Virtual Address,Virtual IPv6 Address,Bytes Received,Bytes Sent,Connected Since,Connected Since (time_t),Username,Client ID,Peer ID,Data Channel Cipher\n"
	// OpenVPN 2.4 has no data channel cipher.
	headerV24 = "TITLE,OpenVPN 2.4.12\n" +
		"TIME,2026-12-16 16:15:06,1797437706\n" +
		"HEADER,CLIENT_LIST,Common Name,Real Address,Virtual Address,Virtual IPv6 Address,Bytes Received,Bytes Sent,Connected Since,Connected Since (time_t),Username,Client ID,Peer ID\n"
	footer = "HEADER,ROUTING_TABLE,Virtual Address,Common Name,Real Address,Last Ref,Last Ref (time_t)\n" +
		"ROUTING_TABLE,10.99.0.2,alice,192.0.2.3:47835,2026-12-16 16:14:59,1797437699\n" +
		"GLOBAL_STATS,Max bcast/mcast queue length,2\n" +
		"GLOBAL_STATS,dco_enabled,0\n" +
		"END\n"

	alice = "CLIENT_LIST,alice,192.0.2.3:47835,10.99.0.2,,3355,3283,2026-12-16 16:14:59,1797437699,UNDEF,0,0"
	bob   = "CLIENT_LIST,bob,192.0.2.4:39195,10.99.0.3,,3468,3287,2026-12-16 16:15:00,1797437700,UNDEF,1,1"

	aliceLabels = `common_name="alice",connection_time="1797437699",real_address="192.0.2.3:47835",status_path="PATH",username="UNDEF",virtual_address="10.99.0.2"`
	// Labels are sorted by name, the cipher is between connection_time and real_address.
	aliceInfoLabels = `common_name="alice",connection_time="1797437699",data_channel_cipher="AES-256-GCM",real_address="192.0.2.3:47835",status_path="PATH",username="UNDEF",virtual_address="10.99.0.2"`
	bobInfoLabels   = `common_name="bob",connection_time="1797437700",data_channel_cipher="CHACHA20-POLY1305",real_address="192.0.2.4:39195",status_path="PATH",username="UNDEF",virtual_address="10.99.0.3"`
)

// scrape exports the status file content and returns the samples of all
// openvpn_* metrics, with the status path replaced by PATH.
func scrape(t *testing.T, content string, ignoreIndividuals bool) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "status.log")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	exporter, err := NewOpenVPNExporter([]string{path}, ignoreIndividuals)
	if err != nil {
		t.Fatal(err)
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(exporter)

	recorder := httptest.NewRecorder()
	promhttp.HandlerFor(registry, promhttp.HandlerOpts{}).ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	if recorder.Code != 200 {
		t.Fatalf("scrape failed with status %d: %s", recorder.Code, recorder.Body)
	}
	var samples []string
	for line := range strings.Lines(recorder.Body.String()) {
		if strings.HasPrefix(line, "openvpn_") {
			samples = append(samples, strings.TrimSpace(strings.ReplaceAll(line, path, "PATH")))
		}
	}
	return samples
}

// withPrefix returns the samples of the given metric.
func withPrefix(samples []string, metric string) []string {
	var found []string
	for _, sample := range samples {
		if strings.HasPrefix(sample, metric+"{") {
			found = append(found, sample)
		}
	}
	return found
}

func TestServerClientMetrics(t *testing.T) {
	const (
		up             = "openvpn_up"
		received       = "openvpn_server_client_received_bytes_total"
		connectedSince = "openvpn_server_client_connected_since_seconds"
		info           = "openvpn_server_client_info"
	)
	status := header + alice + ",AES-256-GCM\n" + bob + ",CHACHA20-POLY1305\n" + footer

	tests := []struct {
		name              string
		content           string
		ignoreIndividuals bool
		want              map[string][]string
	}{
		{
			name:    "format version 2",
			content: status,
			want: map[string][]string{
				up:       {`openvpn_up{status_path="PATH"} 1`},
				received: {received + `{` + aliceLabels + `} 3355`, received + `{common_name="bob",connection_time="1797437700",real_address="192.0.2.4:39195",status_path="PATH",username="UNDEF",virtual_address="10.99.0.3"} 3468`},
				connectedSince: {
					connectedSince + `{` + aliceLabels + `} 1.797437699e+09`,
					connectedSince + `{common_name="bob",connection_time="1797437700",real_address="192.0.2.4:39195",status_path="PATH",username="UNDEF",virtual_address="10.99.0.3"} 1.7974377e+09`,
				},
				info: {info + `{` + aliceInfoLabels + `} 1`, info + `{` + bobInfoLabels + `} 1`},
			},
		},
		{
			name:    "format version 3",
			content: strings.ReplaceAll(status, ",", "\t"),
			want: map[string][]string{
				up:   {`openvpn_up{status_path="PATH"} 1`},
				info: {info + `{` + aliceInfoLabels + `} 1`, info + `{` + bobInfoLabels + `} 1`},
			},
		},
		{
			name:    "OpenVPN 2.4 without data channel cipher",
			content: headerV24 + alice + "\n" + footer,
			want: map[string][]string{
				up:             {`openvpn_up{status_path="PATH"} 1`},
				connectedSince: {connectedSince + `{` + aliceLabels + `} 1.797437699e+09`},
				info:           nil,
			},
		},
		{
			name:    "empty data channel cipher",
			content: header + alice + ",\n" + footer,
			want: map[string][]string{
				up:   {`openvpn_up{status_path="PATH"} 1`},
				info: nil,
			},
		},
		{
			// The second connection of alice only has label values which were
			// already used by other clients, but the combination is new.
			name: "ignore individuals with several connections per common name",
			content: header + alice + ",AES-256-GCM\n" + bob + ",CHACHA20-POLY1305\n" +
				alice + ",CHACHA20-POLY1305\n" + alice + ",AES-256-GCM\n" + footer,
			ignoreIndividuals: true,
			want: map[string][]string{
				up:             {`openvpn_up{status_path="PATH"} 1`},
				connectedSince: {connectedSince + `{common_name="alice",status_path="PATH"} 1.797437699e+09`, connectedSince + `{common_name="bob",status_path="PATH"} 1.7974377e+09`},
				info: {
					info + `{common_name="alice",data_channel_cipher="AES-256-GCM",status_path="PATH"} 1`,
					info + `{common_name="alice",data_channel_cipher="CHACHA20-POLY1305",status_path="PATH"} 1`,
					info + `{common_name="bob",data_channel_cipher="CHACHA20-POLY1305",status_path="PATH"} 1`,
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			samples := scrape(t, tt.content, tt.ignoreIndividuals)
			for metric, want := range tt.want {
				got := strings.Join(withPrefix(samples, metric), "\n")
				if got != strings.Join(want, "\n") {
					t.Errorf("%s:\ngot:\n%s\nwant:\n%s", metric, got, strings.Join(want, "\n"))
				}
			}
		})
	}
}
