package dns

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	testAK = "AKIDTESTACCESSKEY001"
	testSK = "sEcReTtEsTkEy/0123456789+abcdefghijklmn"
)

func secret(namespace, name string, data map[string]string) *corev1.Secret {
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Data:       map[string][]byte{},
	}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

func refs(name string) OpenTelekomCloudDNSProviderConfig {
	return OpenTelekomCloudDNSProviderConfig{
		Region:             "eu-de",
		AccessKeySecretRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "accessKey"},
		SecretKeySecretRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "secretKey"},
	}
}

func TestLoadCredentials(t *testing.T) {
	client := fake.NewClientset(
		secret("cert-manager", "creds", map[string]string{"accessKey": testAK, "secretKey": testSK}),
		secret("cert-manager", "creds-newline", map[string]string{"accessKey": testAK + "\n", "secretKey": " " + testSK + "\n"}),
		secret("cert-manager", "creds-no-sk", map[string]string{"accessKey": testAK}),
		secret("cert-manager", "creds-empty-sk", map[string]string{"accessKey": testAK, "secretKey": " \n"}),
		secret("other", "only-elsewhere", map[string]string{"accessKey": testAK, "secretKey": testSK}),
	)

	tests := []struct {
		name      string
		namespace string
		cfg       OpenTelekomCloudDNSProviderConfig
		wantErr   string
	}{
		{name: "ok", namespace: "cert-manager", cfg: refs("creds")},
		{name: "values are trimmed", namespace: "cert-manager", cfg: refs("creds-newline")},
		{name: "missing secret", namespace: "cert-manager", cfg: refs("nope"), wantErr: "secret cert-manager/nope not found"},
		{name: "secret in another namespace", namespace: "cert-manager", cfg: refs("only-elsewhere"), wantErr: "secret cert-manager/only-elsewhere not found"},
		{name: "missing key", namespace: "cert-manager", cfg: refs("creds-no-sk"), wantErr: `secretKeySecretRef: key "secretKey" not found`},
		{name: "empty value", namespace: "cert-manager", cfg: refs("creds-empty-sk"), wantErr: `secretKeySecretRef: key "secretKey" in secret cert-manager/creds-empty-sk is empty`},
		{name: "nil ref", namespace: "cert-manager", cfg: OpenTelekomCloudDNSProviderConfig{}, wantErr: "accessKeySecretRef is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadCredentials(context.Background(), client, tt.namespace, tt.cfg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("loadCredentials() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadCredentials() unexpected error: %v", err)
			}
			if got.accessKey != testAK || got.secretKey != testSK {
				t.Fatalf("loadCredentials() returned wrong keys")
			}
		})
	}
}

func TestCredentialsNeverPrinted(t *testing.T) {
	c := credentials{accessKey: testAK, secretKey: testSK}
	for _, s := range []string{
		fmt.Sprint(c), fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), c.String(),
		fmt.Sprintf("%v", &c), fmt.Sprintf("%v", c.MarshalLog()),
	} {
		if strings.Contains(s, testAK) || strings.Contains(s, testSK) {
			t.Fatalf("credentials leaked in %q", s)
		}
	}
}

func TestRedact(t *testing.T) {
	c := credentials{accessKey: testAK, secretKey: testSK}
	if c.redact(nil) != nil {
		t.Fatal("redact(nil) must be nil")
	}

	plain := errors.New("nothing secret here")
	if got := c.redact(plain); got != plain {
		t.Fatalf("redact() must return errors without secrets unchanged, got %v", got)
	}

	wrapped := fmt.Errorf("outer: %w", fmt.Errorf("signing with %s/%s failed", testAK, testSK))
	got := c.redact(wrapped)
	if strings.Contains(got.Error(), testAK) || strings.Contains(got.Error(), testSK) {
		t.Fatalf("redact() leaked a key: %v", got)
	}
	if !strings.Contains(got.Error(), "signing with "+redacted+"/"+redacted+" failed") {
		t.Fatalf("redact() = %q, want the keys replaced", got)
	}
	for e := errors.Unwrap(got); e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), testSK) {
			t.Fatal("redacted error must not unwrap to the unredacted error")
		}
	}

	if got := (credentials{}).redact(plain); got != plain {
		t.Fatal("empty credentials must not change errors")
	}
}
