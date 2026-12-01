package k8s

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"

	"kumox/internal/config"
	"kumox/internal/model"
)

const (
	labelVMID        = "kumox.io/vmid"
	labelProxmoxHost = "kumox.io/proxmox-host"
)

// LiveClient implements Client using Kubernetes client-go.
type LiveClient struct {
	clientset    kubernetes.Interface
	restConfig   *rest.Config
	cfg          config.KubernetesConfig
	pollInterval time.Duration
}

// NewLiveClient resolves kubeconfig / in-cluster credentials and connects to the Kubernetes API.
func NewLiveClient(cfg config.KubernetesConfig) (*LiveClient, error) {
	restCfg, err := loadRESTConfig(cfg.KubeconfigPath)
	if err != nil {
		return nil, fmt.Errorf("load kubernetes config: %w", err)
	}
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes clientset: %w", err)
	}
	return NewLiveClientFromInterface(cs, restCfg, cfg), nil
}

// NewLiveClientFromInterface builds a LiveClient from an existing kubernetes.Interface (useful for tests).
func NewLiveClientFromInterface(clientset kubernetes.Interface, restConfig *rest.Config, cfg config.KubernetesConfig) *LiveClient {
	if cfg.ManagedLabelKey == "" {
		cfg.ManagedLabelKey = "kumox.io/managed"
	}
	if cfg.ManagedLabelValue == "" {
		cfg.ManagedLabelValue = "true"
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = 2 * time.Minute
	}
	return &LiveClient{
		clientset:    clientset,
		restConfig:   restConfig,
		cfg:          cfg,
		pollInterval: 2 * time.Second,
	}
}

func loadRESTConfig(kubeconfigPath string) (*rest.Config, error) {
	if p := strings.TrimSpace(kubeconfigPath); p != "" {
		return clientcmd.BuildConfigFromFlags("", p)
	}
	if env := strings.TrimSpace(os.Getenv("KUBECONFIG")); env != "" {
		return clientcmd.BuildConfigFromFlags("", env)
	}
	if cfg, err := rest.InClusterConfig(); err == nil {
		return cfg, nil
	}
	if home := homedir.HomeDir(); home != "" {
		defaultPath := filepath.Join(home, ".kube", "config")
		if _, err := os.Stat(defaultPath); err == nil {
			return clientcmd.BuildConfigFromFlags("", defaultPath)
		}
	}
	return nil, errors.New("no kubeconfig_path, KUBECONFIG, in-cluster config, or ~/.kube/config found")
}

// ListWorkers returns all non-control-plane cluster nodes with pod counts and management metadata.
func (c *LiveClient) ListWorkers(ctx context.Context) ([]model.WorkerNode, error) {
	nodeList, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}

	podList, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: "status.phase!=Succeeded,status.phase!=Failed",
	})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}

	podCountByNode := make(map[string]int)
	for _, p := range podList.Items {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if p.Spec.NodeName != "" {
			podCountByNode[p.Spec.NodeName]++
		}
	}

	workers := make([]model.WorkerNode, 0, len(nodeList.Items))
	for _, n := range nodeList.Items {
		if isControlPlaneNode(n) {
			continue
		}

		ready, notReadySince := extractReadyStatus(n)
		vmid := parseVMID(n)
		managed := n.Labels[c.cfg.ManagedLabelKey] == c.cfg.ManagedLabelValue

		workers = append(workers, model.WorkerNode{
			Name:          n.Name,
			VMID:          vmid,
			ProxmoxHost:   n.Labels[labelProxmoxHost],
			IP:            extractInternalIP(n),
			Ready:         ready,
			Unschedulable: n.Spec.Unschedulable,
			Managed:       managed,
			PodCount:      podCountByNode[n.Name],
			NotReadySince: notReadySince,
			JoinedAt:      n.CreationTimestamp.Time,
		})
	}
	return workers, nil
}

// CountPendingPods counts pods blocked from scheduling due to insufficient cluster resources.
func (c *LiveClient) CountPendingPods(ctx context.Context) (int, error) {
	pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: "status.phase=Pending",
	})
	if err != nil {
		return 0, fmt.Errorf("list pending pods: %w", err)
	}

	count := 0
	for _, p := range pods.Items {
		if p.Status.Phase != corev1.PodPending {
			continue
		}
		for _, cond := range p.Status.Conditions {
			if cond.Type == corev1.PodScheduled &&
				cond.Status == corev1.ConditionFalse &&
				cond.Reason == corev1.PodReasonUnschedulable {
				count++
				break
			}
		}
	}
	return count, nil
}

// CreateBootstrapToken creates a short-lived kubeadm bootstrap token Secret in kube-system.
func (c *LiveClient) CreateBootstrapToken(ctx context.Context, ttl time.Duration) (string, error) {
	tokenID := randomTokenPart(6)
	tokenSecret := randomTokenPart(16)
	expiration := time.Now().UTC().Add(ttl).Format(time.RFC3339)

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("bootstrap-token-%s", tokenID),
			Namespace: "kube-system",
		},
		Type: corev1.SecretTypeBootstrapToken,
		StringData: map[string]string{
			"token-id":                       tokenID,
			"token-secret":                   tokenSecret,
			"expiration":                     expiration,
			"usage-bootstrap-authentication": "true",
			"usage-bootstrap-signing":        "true",
			"auth-extra-groups":              "system:bootstrappers:kubeadm:default-node-token",
		},
	}

	if _, err := c.clientset.CoreV1().Secrets("kube-system").Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("create bootstrap token secret: %w", err)
	}
	return fmt.Sprintf("%s.%s", tokenID, tokenSecret), nil
}

// GetCACertHash computes the kubeadm-compatible sha256 SPKI hash of the cluster CA certificate.
func (c *LiveClient) GetCACertHash(ctx context.Context) (string, error) {
	caPEM, err := c.resolveCACertPEM(ctx)
	if err != nil {
		return "", err
	}
	return hashCACertPEM(caPEM)
}

func (c *LiveClient) resolveCACertPEM(ctx context.Context) ([]byte, error) {
	cm, err := c.clientset.CoreV1().ConfigMaps("kube-public").Get(ctx, "cluster-info", metav1.GetOptions{})
	if err == nil {
		if rawKC, ok := cm.Data["kubeconfig"]; ok && strings.TrimSpace(rawKC) != "" {
			if kc, loadErr := clientcmd.Load([]byte(rawKC)); loadErr == nil {
				for _, cluster := range kc.Clusters {
					if len(cluster.CertificateAuthorityData) > 0 {
						return cluster.CertificateAuthorityData, nil
					}
				}
			}
		}
	}

	if c.restConfig != nil {
		if len(c.restConfig.CAData) > 0 {
			return c.restConfig.CAData, nil
		}
		if c.restConfig.CAFile != "" {
			data, readErr := os.ReadFile(c.restConfig.CAFile)
			if readErr == nil && len(data) > 0 {
				return data, nil
			}
		}
	}
	return nil, errors.New("unable to locate cluster CA certificate from kube-public/cluster-info or kubeconfig")
}

func hashCACertPEM(caPEM []byte) (string, error) {
	block, _ := pem.Decode(caPEM)
	if block == nil {
		return "", errors.New("failed to decode CA PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("parse CA certificate: %w", err)
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// CanSafelyDrainPDB verifies no PodDisruptionBudget blocks evicting pods from nodeName.
func (c *LiveClient) CanSafelyDrainPDB(ctx context.Context, nodeName string) (bool, error) {
	evictable, err := c.listEvictablePodsOnNode(ctx, nodeName)
	if err != nil {
		return false, err
	}
	if len(evictable) == 0 {
		return true, nil
	}

	byNamespace := make(map[string][]corev1.Pod)
	for _, p := range evictable {
		byNamespace[p.Namespace] = append(byNamespace[p.Namespace], p)
	}

	for ns, nsPods := range byNamespace {
		pdbList, err := c.clientset.PolicyV1().PodDisruptionBudgets(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return false, fmt.Errorf("list PDBs in namespace %s: %w", ns, err)
		}
		for _, pdb := range pdbList.Items {
			sel, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
			if err != nil {
				return false, fmt.Errorf("parse selector for PDB %s/%s: %w", ns, pdb.Name, err)
			}
			matched := 0
			for _, p := range nsPods {
				if sel.Matches(labels.Set(p.Labels)) {
					matched++
				}
			}
			if matched > 0 && pdb.Status.DisruptionsAllowed < 1 {
				return false, nil
			}
		}
	}
	return true, nil
}

// CordonNode marks nodeName unschedulable.
func (c *LiveClient) CordonNode(ctx context.Context, nodeName string) error {
	return c.setNodeUnschedulable(ctx, nodeName, true)
}

// UncordonNode marks nodeName schedulable again (rollback after a failed drain).
func (c *LiveClient) UncordonNode(ctx context.Context, nodeName string) error {
	return c.setNodeUnschedulable(ctx, nodeName, false)
}

func (c *LiveClient) setNodeUnschedulable(ctx context.Context, nodeName string, unschedulable bool) error {
	patch := []byte(fmt.Sprintf(`{"spec":{"unschedulable":%t}}`, unschedulable))
	_, err := c.clientset.CoreV1().Nodes().Patch(ctx, nodeName, types.StrategicMergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		action := "cordon"
		if !unschedulable {
			action = "uncordon"
		}
		return fmt.Errorf("%s node %s: %w", action, nodeName, err)
	}
	return nil
}

// DrainNode incrementally evicts all non-DaemonSet, non-mirror pods from nodeName,
// retrying on 429 TooManyRequests (e.g. PDB maxUnavailable) until DrainTimeout expires.
func (c *LiveClient) DrainNode(ctx context.Context, nodeName string) error {
	deadline := time.Now().Add(c.cfg.DrainTimeout)
	for {
		remaining, err := c.listEvictablePodsOnNode(ctx, nodeName)
		if err != nil {
			return err
		}
		if len(remaining) == 0 {
			return nil
		}

		for _, p := range remaining {
			if p.DeletionTimestamp != nil {
				continue
			}
			eviction := &policyv1.Eviction{
				ObjectMeta: metav1.ObjectMeta{
					Name:      p.Name,
					Namespace: p.Namespace,
				},
			}
			err := c.clientset.PolicyV1().Evictions(p.Namespace).Evict(ctx, eviction)
			if err == nil || apierrors.IsNotFound(err) || apierrors.IsTooManyRequests(err) {
				continue
			}
			return fmt.Errorf("evict pod %s/%s: %w", p.Namespace, p.Name, err)
		}

		remaining, err = c.listEvictablePodsOnNode(ctx, nodeName)
		if err != nil {
			return err
		}
		if len(remaining) == 0 {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("timed out draining node %s (%d pods remaining)", nodeName, len(remaining))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollInterval):
		}
	}
}

// DeleteNode deletes nodeName from the Kubernetes API, ignoring NotFound.
func (c *LiveClient) DeleteNode(ctx context.Context, nodeName string) error {
	err := c.clientset.CoreV1().Nodes().Delete(ctx, nodeName, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete node %s: %w", nodeName, err)
	}
	return nil
}

// WaitNodeReady polls until nodeName reports ConditionReady=True or timeout expires.
func (c *LiveClient) WaitNodeReady(ctx context.Context, nodeName string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		node, err := c.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
		if err == nil {
			if ready, _ := extractReadyStatus(*node); ready {
				return nil
			}
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get node %s: %w", nodeName, err)
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for node %q to become Ready", nodeName)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollInterval):
		}
	}
}

// LabelManagedNode attaches Kumox management labels (managed, VMID, Proxmox host) to nodeName.
func (c *LiveClient) LabelManagedNode(ctx context.Context, nodeName string, vmid int, proxmoxHost string) error {
	payload := map[string]any{
		"metadata": map[string]any{
			"labels": map[string]string{
				c.cfg.ManagedLabelKey: c.cfg.ManagedLabelValue,
				labelVMID:             strconv.Itoa(vmid),
				labelProxmoxHost:      proxmoxHost,
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = c.clientset.CoreV1().Nodes().Patch(ctx, nodeName, types.StrategicMergePatchType, raw, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("label node %s: %w", nodeName, err)
	}
	return nil
}

func (c *LiveClient) listEvictablePodsOnNode(ctx context.Context, nodeName string) ([]corev1.Pod, error) {
	pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		FieldSelector: fmt.Sprintf("spec.nodeName=%s,status.phase!=Succeeded,status.phase!=Failed", nodeName),
	})
	if err != nil {
		return nil, fmt.Errorf("list pods on node %s: %w", nodeName, err)
	}

	out := make([]corev1.Pod, 0, len(pods.Items))
	for _, p := range pods.Items {
		if p.Spec.NodeName != nodeName {
			continue
		}
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if isMirrorPod(p) || isDaemonSetPod(p) {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func isControlPlaneNode(n corev1.Node) bool {
	if _, ok := n.Labels["node-role.kubernetes.io/control-plane"]; ok {
		return true
	}
	if _, ok := n.Labels["node-role.kubernetes.io/master"]; ok {
		return true
	}
	return false
}

func extractReadyStatus(n corev1.Node) (bool, time.Time) {
	for _, cond := range n.Status.Conditions {
		if cond.Type == corev1.NodeReady {
			if cond.Status == corev1.ConditionTrue {
				return true, time.Time{}
			}
			return false, cond.LastTransitionTime.Time
		}
	}
	return false, n.CreationTimestamp.Time
}

func extractInternalIP(n corev1.Node) string {
	for _, addr := range n.Status.Addresses {
		if addr.Type == corev1.NodeInternalIP {
			return addr.Address
		}
	}
	return ""
}

func parseVMID(n corev1.Node) int {
	if v, ok := n.Labels[labelVMID]; ok {
		if id, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && id > 0 {
			return id
		}
	}
	idx := strings.LastIndex(n.Name, "-")
	if idx > 0 && idx+1 < len(n.Name) {
		if id, err := strconv.Atoi(n.Name[idx+1:]); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func isMirrorPod(p corev1.Pod) bool {
	_, ok := p.Annotations[corev1.MirrorPodAnnotationKey]
	return ok
}

func isDaemonSetPod(p corev1.Pod) bool {
	ctrl := metav1.GetControllerOf(&p)
	return ctrl != nil && ctrl.Kind == "DaemonSet"
}
