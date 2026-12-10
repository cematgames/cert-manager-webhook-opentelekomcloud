package dns

import (
	"context"
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const redacted = "[REDACTED]"

// credentials is an OTC access key / secret key pair. It is kept in memory
// only, for one operation. Its String, GoString and MarshalLog methods never
// reveal the keys, so printing or logging it by mistake is safe.
type credentials struct {
	accessKey string
	secretKey string
}

func (credentials) String() string     { return "credentials{" + redacted + "}" }
func (c credentials) GoString() string { return c.String() }

// MarshalLog implements logr.Marshaler.
func (c credentials) MarshalLog() any { return c.String() }

// redact replaces any occurrence of the keys in err's message. The returned
// error does not unwrap to err, so the unredacted message cannot leak through
// errors.Unwrap either.
func (c credentials) redact(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	out := msg
	for _, secret := range []string{c.secretKey, c.accessKey} {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, redacted)
		}
	}
	if out == msg {
		return err
	}
	return errors.New(out)
}

// loadCredentials reads the access and secret keys referenced by cfg from
// Secrets in namespace. cfg must have passed ParseConfig.
func loadCredentials(ctx context.Context, client kubernetes.Interface, namespace string, cfg OpenTelekomCloudDNSProviderConfig) (credentials, error) {
	ak, err := readSecretKey(ctx, client, namespace, "accessKeySecretRef", cfg.AccessKeySecretRef)
	if err != nil {
		return credentials{}, err
	}
	sk, err := readSecretKey(ctx, client, namespace, "secretKeySecretRef", cfg.SecretKeySecretRef)
	if err != nil {
		return credentials{}, err
	}
	return credentials{accessKey: ak, secretKey: sk}, nil
}

func readSecretKey(ctx context.Context, client kubernetes.Interface, namespace, field string, ref *corev1.SecretKeySelector) (string, error) {
	if ref == nil {
		return "", fmt.Errorf("%s is required", field)
	}
	secret, err := client.CoreV1().Secrets(namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", fmt.Errorf("%s: secret %s/%s not found", field, namespace, ref.Name)
	}
	if err != nil {
		return "", fmt.Errorf("%s: reading secret %s/%s: %w", field, namespace, ref.Name, err)
	}
	data, ok := secret.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("%s: key %q not found in secret %s/%s", field, ref.Key, namespace, ref.Name)
	}
	// Secrets written by vault tooling often end with a newline.
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("%s: key %q in secret %s/%s is empty", field, ref.Key, namespace, ref.Name)
	}
	return value, nil
}
