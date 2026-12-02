package main

import (
	"strings"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestLoadKubeconfigLocalAuthPolicy(t *testing.T) {
	cases := []struct {
		name   string
		change func(*clientcmdapi.Cluster, *clientcmdapi.AuthInfo)
	}{
		{"exec helper", func(_ *clientcmdapi.Cluster, auth *clientcmdapi.AuthInfo) {
			auth.Exec = &clientcmdapi.ExecConfig{Command: "fixture-credential-helper"}
		}},
		{"legacy auth provider", func(_ *clientcmdapi.Cluster, auth *clientcmdapi.AuthInfo) {
			auth.AuthProvider = &clientcmdapi.AuthProviderConfig{Name: "fixture-auth-provider"}
		}},
		{"token file", func(_ *clientcmdapi.Cluster, auth *clientcmdapi.AuthInfo) {
			auth.TokenFile = "fixtures/token.txt"
		}},
		{"certificate file", func(_ *clientcmdapi.Cluster, auth *clientcmdapi.AuthInfo) {
			auth.ClientCertificate = "fixtures/client.crt"
		}},
		{"private key file", func(_ *clientcmdapi.Cluster, auth *clientcmdapi.AuthInfo) {
			auth.ClientKey = "fixtures/client.key"
		}},
		{"CA file", func(cluster *clientcmdapi.Cluster, _ *clientcmdapi.AuthInfo) {
			cluster.CertificateAuthority = "fixtures/ca.crt"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := localAuthFixture()
			tc.change(config.Clusters["cluster"], config.AuthInfos["inline"])
			data, err := clientcmd.Write(config)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := loadKubeconfig(data, false); err == nil || !strings.Contains(err.Error(), localAuthEnv) {
				t.Fatalf("disabled: error=%v", err)
			}
			if _, err := loadKubeconfig(data, true); err != nil {
				t.Fatalf("explicitly enabled: %v", err)
			}
		})
	}
}

func TestLoadKubeconfigAllowsInlineActiveContext(t *testing.T) {
	config := localAuthFixture()
	config.Clusters["other"] = &clientcmdapi.Cluster{Server: "https://other.example", CertificateAuthority: "fixtures/other-ca.crt"}
	config.AuthInfos["other"] = &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{Command: "other-fixture-helper"}}
	config.Contexts["other"] = &clientcmdapi.Context{Cluster: "other", AuthInfo: "other"}
	data, err := clientcmd.Write(config)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := loadKubeconfig(data, false)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.CurrentContext != config.CurrentContext || parsed.AuthInfos["inline"].Token != "fixture-token" {
		t.Fatalf("selected context or inline credential was changed")
	}
}

func TestHealthCheckUsesLocalAuthPolicy(t *testing.T) {
	previous := allowLocalAuth
	allowLocalAuth = false
	t.Cleanup(func() { allowLocalAuth = previous })
	config := localAuthFixture()
	config.AuthInfos["inline"].TokenFile = "fixtures/token.txt"
	data, err := clientcmd.Write(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx := newFake(map[string]string{"kubeconfig": string(data)})
	out, err := opHealthCheck(ctx, &HealthCheckIn{})
	if err != nil || out.OK || !strings.Contains(out.Message, localAuthEnv) {
		t.Fatalf("opHealthCheck returned %+v, %v", out, err)
	}
}

func localAuthFixture() clientcmdapi.Config {
	return clientcmdapi.Config{
		CurrentContext: "fixture",
		Contexts:       map[string]*clientcmdapi.Context{"fixture": {Cluster: "cluster", AuthInfo: "inline"}},
		Clusters:       map[string]*clientcmdapi.Cluster{"cluster": {Server: "https://cluster.example"}},
		AuthInfos:      map[string]*clientcmdapi.AuthInfo{"inline": {Token: "fixture-token"}},
	}
}
