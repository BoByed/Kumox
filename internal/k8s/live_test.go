package k8s

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"kumox/internal/config"
)

func TestLiveClientListWorkersAndPendingPods(t *testing.T) {
	now := time.Now().Add(-5 * time.Minute)
	cs := fake.NewSimpleClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "k8s-master",
				Labels: map[string]string{"node-role.kubernetes.io/control-plane": ""},
			},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			},
		},
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: "k8s-worker-201",
				Labels: map[string]string{
					"kumox.io/managed":     "true",
					"kumox.io/vmid":        "201",
					"kumox.io/proxmox-host": "pve-k8s-1",
				},
			},
			Status: corev1.NodeStatus{
				Addresses:  []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.168.31.101"}},
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			},
		},
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "k8s-worker-202"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{
					Type:               corev1.NodeReady,
					Status:             corev1.ConditionFalse,
					LastTransitionTime: metav1.NewTime(now),
				}},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "app-1", Namespace: "default"},
			Spec:       corev1.PodSpec{NodeName: "k8s-worker-201"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pending-unsched", Namespace: "default"},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{{
					Type:   corev1.PodScheduled,
					Status: corev1.ConditionFalse,
					Reason: corev1.PodReasonUnschedulable,
				}},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "pending-pulling", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodPending},
		},
	)

	client := NewLiveClientFromInterface(cs, nil, config.KubernetesConfig{
		ManagedLabelKey:   "kumox.io/managed",
		ManagedLabelValue: "true",
	})

	workers, err := client.ListWorkers(context.Background())
	if err != nil {
		t.Fatalf("ListWorkers failed: %v", err)
	}
	if len(workers) != 2 {
		t.Fatalf("expected 2 workers (excluding control-plane), got %d", len(workers))
	}

	pending, err := client.CountPendingPods(context.Background())
	if err != nil {
		t.Fatalf("CountPendingPods failed: %v", err)
	}
	if pending != 1 {
		t.Fatalf("expected 1 unschedulable pending pod, got %d", pending)
	}
}

func TestLiveClientBootstrapTokenAndCACertHash(t *testing.T) {
	caPEM := generateTestCAPEM(t)
	kcBytes, err := clientcmd.Write(clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{
			"": {
				Server:                   "https://192.168.31.187:6443",
				CertificateAuthorityData: caPEM,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal test kubeconfig: %v", err)
	}

	cs := fake.NewSimpleClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-info", Namespace: "kube-public"},
		Data:       map[string]string{"kubeconfig": string(kcBytes)},
	})

	client := NewLiveClientFromInterface(cs, nil, config.KubernetesConfig{})

	tok, err := client.CreateBootstrapToken(context.Background(), 5*time.Minute)
	if err != nil {
		t.Fatalf("CreateBootstrapToken failed: %v", err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 2 || len(parts[0]) != 6 || len(parts[1]) != 16 {
		t.Fatalf("unexpected token format: %q", tok)
	}

	secrets, err := cs.CoreV1().Secrets("kube-system").List(context.Background(), metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 1 {
		t.Fatalf("expected 1 bootstrap secret in kube-system, got %d (err=%v)", len(secrets.Items), err)
	}

	hash, err := client.GetCACertHash(context.Background())
	if err != nil {
		t.Fatalf("GetCACertHash failed: %v", err)
	}
	if !strings.HasPrefix(hash, "sha256:") || len(hash) != len("sha256:")+64 {
		t.Fatalf("unexpected CA cert hash: %q", hash)
	}
}

func TestLiveClientPDBCheckCordonLabelAndWaitReady(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "k8s-worker-205"},
			Status: corev1.NodeStatus{
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "web-1",
				Namespace: "default",
				Labels:    map[string]string{"app": "web"},
			},
			Spec:   corev1.PodSpec{NodeName: "k8s-worker-205"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Name: "web-pdb", Namespace: "default"},
			Spec: policyv1.PodDisruptionBudgetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			},
			Status: policyv1.PodDisruptionBudgetStatus{DisruptionsAllowed: 0},
		},
	)

	client := NewLiveClientFromInterface(cs, nil, config.KubernetesConfig{
		ManagedLabelKey:   "kumox.io/managed",
		ManagedLabelValue: "true",
	})
	client.pollInterval = time.Millisecond

	safe, err := client.CanSafelyDrainPDB(context.Background(), "k8s-worker-205")
	if err != nil {
		t.Fatalf("CanSafelyDrainPDB failed: %v", err)
	}
	if safe {
		t.Fatal("expected PDB with DisruptionsAllowed=0 to block drain")
	}

	if err := client.LabelManagedNode(context.Background(), "k8s-worker-205", 205, "pve-k8s-1"); err != nil {
		t.Fatalf("LabelManagedNode failed: %v", err)
	}
	if err := client.CordonNode(context.Background(), "k8s-worker-205"); err != nil {
		t.Fatalf("CordonNode failed: %v", err)
	}
	if err := client.WaitNodeReady(context.Background(), "k8s-worker-205", time.Second); err != nil {
		t.Fatalf("WaitNodeReady failed: %v", err)
	}

	node, err := cs.CoreV1().Nodes().Get(context.Background(), "k8s-worker-205", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get node failed: %v", err)
	}
	if !node.Spec.Unschedulable || node.Labels["kumox.io/managed"] != "true" || node.Labels["kumox.io/vmid"] != "205" {
		t.Fatalf("unexpected node state after cordon+label: spec=%+v labels=%+v", node.Spec, node.Labels)
	}

	if err := client.UncordonNode(context.Background(), "k8s-worker-205"); err != nil {
		t.Fatalf("UncordonNode failed: %v", err)
	}
	node, err = cs.CoreV1().Nodes().Get(context.Background(), "k8s-worker-205", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get node after uncordon failed: %v", err)
	}
	if node.Spec.Unschedulable {
		t.Fatal("expected UncordonNode to reset spec.unschedulable to false")
	}

	if err := client.DeleteNode(context.Background(), "k8s-worker-205"); err != nil {
		t.Fatalf("DeleteNode failed: %v", err)
	}
	if err := client.DeleteNode(context.Background(), "k8s-worker-205"); err != nil {
		t.Fatalf("idempotent DeleteNode failed: %v", err)
	}
}

func TestLiveClientCanSafelyDrainPDBMaxUnavailable1(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "web-1",
				Namespace: "default",
				Labels:    map[string]string{"app": "web"},
			},
			Spec:   corev1.PodSpec{NodeName: "k8s-worker-205"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "web-2",
				Namespace: "default",
				Labels:    map[string]string{"app": "web"},
			},
			Spec:   corev1.PodSpec{NodeName: "k8s-worker-205"},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Name: "web-pdb", Namespace: "default"},
			Spec: policyv1.PodDisruptionBudgetSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			},
			Status: policyv1.PodDisruptionBudgetStatus{DisruptionsAllowed: 1},
		},
	)

	client := NewLiveClientFromInterface(cs, nil, config.KubernetesConfig{})

	// 2 matching pods on node with maxUnavailable=1 (DisruptionsAllowed=1) -> allowed to drain incrementally
	safe, err := client.CanSafelyDrainPDB(context.Background(), "k8s-worker-205")
	if err != nil {
		t.Fatalf("CanSafelyDrainPDB failed: %v", err)
	}
	if !safe {
		t.Fatal("expected PDB with DisruptionsAllowed=1 to allow incremental drain even with 2 pods on node")
	}

	// Update DisruptionsAllowed to 0 -> blocked
	pdb, err := cs.PolicyV1().PodDisruptionBudgets("default").Get(context.Background(), "web-pdb", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get PDB failed: %v", err)
	}
	pdb.Status.DisruptionsAllowed = 0
	if _, err := cs.PolicyV1().PodDisruptionBudgets("default").UpdateStatus(context.Background(), pdb, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("UpdateStatus PDB failed: %v", err)
	}

	safe, err = client.CanSafelyDrainPDB(context.Background(), "k8s-worker-205")
	if err != nil {
		t.Fatalf("CanSafelyDrainPDB failed: %v", err)
	}
	if safe {
		t.Fatal("expected PDB with DisruptionsAllowed=0 to block drain")
	}
}

func TestLiveClientDrainNodeRetriesOn429(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default"},
			Spec:       corev1.PodSpec{NodeName: "k8s-worker-205"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-2", Namespace: "default"},
			Spec:       corev1.PodSpec{NodeName: "k8s-worker-205"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
	)

	var evictCalls atomic.Int32
	cs.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		createAct := action.(k8stesting.CreateAction)
		ev := createAct.GetObject().(*policyv1.Eviction)
		n := evictCalls.Add(1)
		if n == 2 {
			// Simulate PDB maxUnavailable: 1 rejecting the second eviction in the same pass.
			return true, nil, apierrors.NewTooManyRequests("Cannot evict pod as it would violate the pod's disruption budget", 1)
		}
		if err := cs.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), ev.Namespace, ev.Name); err != nil {
			return true, nil, err
		}
		return true, ev, nil
	})

	client := NewLiveClientFromInterface(cs, nil, config.KubernetesConfig{
		DrainTimeout: time.Second,
	})
	client.pollInterval = 5 * time.Millisecond

	if err := client.DrainNode(context.Background(), "k8s-worker-205"); err != nil {
		t.Fatalf("expected DrainNode to succeed after 429 retry, got: %v", err)
	}
	if evictCalls.Load() < 3 {
		t.Fatalf("expected at least 3 eviction attempts (1 ok + 1 429 + 1 retry ok), got %d", evictCalls.Load())
	}
	pods, err := cs.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
	if err != nil || len(pods.Items) != 0 {
		t.Fatalf("expected 0 remaining pods after drain, got %d (err=%v)", len(pods.Items), err)
	}
}

func TestLiveClientDrainNodeTimeoutOnPersistent429(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "stuck-1", Namespace: "default"},
			Spec:       corev1.PodSpec{NodeName: "k8s-worker-205"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		},
	)

	cs.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		return true, nil, apierrors.NewTooManyRequests("PDB blocked", 1)
	})

	client := NewLiveClientFromInterface(cs, nil, config.KubernetesConfig{
		DrainTimeout: 30 * time.Millisecond,
	})
	client.pollInterval = 5 * time.Millisecond

	err := client.DrainNode(context.Background(), "k8s-worker-205")
	if err == nil || !strings.Contains(err.Error(), "timed out draining node") {
		t.Fatalf("expected timeout error on persistent 429, got: %v", err)
	}
}

func generateTestCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kumox-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create test CA cert: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
