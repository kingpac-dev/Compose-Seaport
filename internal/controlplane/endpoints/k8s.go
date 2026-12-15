package endpoints

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"gopkg.in/yaml.v3"
)

func validateK8sSegment(val, field string) error {
	val = strings.TrimSpace(val)
	if val == "" || strings.ContainsAny(val, "/\\?\x00") || strings.Contains(val, "..") {
		return fmt.Errorf("invalid kubernetes %s %q", field, val)
	}
	return nil
}

func (s *Service) k8sRequest(ctx context.Context, ep *types.Endpoint, method, k8sPath string) ([]byte, error) {
	return s.k8sRequestWithBody(ctx, ep, method, k8sPath, "", nil)
}

func (s *Service) k8sRequestWithBody(ctx context.Context, ep *types.Endpoint, method, k8sPath, contentType string, body []byte) ([]byte, error) {
	if ep == nil {
		return nil, fmt.Errorf("endpoint required")
	}
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyKubernetesRequestWithContentType(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, method, k8sPath, contentType, body)
	}
	if ep.EnvType != "kubernetes" && ep.ConnectMode != "kubernetes_api" {
		return nil, fmt.Errorf("endpoint %q is not a kubernetes environment", ep.Name)
	}
	baseURL := strings.TrimSpace(ep.URL)
	if baseURL == "" {
		return nil, fmt.Errorf("kubernetes API URL is not configured")
	}
	if !strings.Contains(baseURL, "://") {
		baseURL = "https://" + baseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if err := security.ValidateExternalURL(baseURL, s.cfg != nil && s.cfg.AllowPrivateURLs); err != nil {
		return nil, err
	}

	tlsCfg, err := s.loadEndpointTLSConfig(ctx, ep)
	if err != nil {
		return nil, err
	}
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	allowPriv := s.cfg != nil && s.cfg.AllowPrivateURLs
	hc := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return security.ValidateExternalURL(req.URL.String(), allowPriv)
		},
	}

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+k8sPath, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, text/plain")
	if len(body) > 0 && strings.TrimSpace(contentType) != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBody))
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("kubernetes API HTTP %d: %s", resp.StatusCode, msg)
	}
	return respBody, nil
}

// ListK8sNamespaces lists Kubernetes namespaces via either Portainer Kubernetes Proxy or direct Kubernetes/K3s API.
func (s *Service) ListK8sNamespaces(ctx context.Context, ep *types.Endpoint) ([]types.K8sNamespaceSummary, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyKubernetesNamespaces(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID)
	}
	raw, err := s.k8sRequest(ctx, ep, http.MethodGet, "/api/v1/namespaces")
	if err != nil {
		return []types.K8sNamespaceSummary{}, err
	}
	var res struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return []types.K8sNamespaceSummary{}, err
	}
	out := make([]types.K8sNamespaceSummary, 0, len(res.Items))
	for _, it := range res.Items {
		out = append(out, types.K8sNamespaceSummary{
			Name:      it.Metadata.Name,
			Status:    it.Status.Phase,
			CreatedAt: it.Metadata.CreationTimestamp,
		})
	}
	return out, nil
}

// ListK8sPods lists Kubernetes pods across all namespaces or a specific namespace.
func (s *Service) ListK8sPods(ctx context.Context, ep *types.Endpoint, namespace string) ([]types.K8sPodSummary, error) {
	k8sPath := "/api/v1/pods"
	if namespace = strings.TrimSpace(namespace); namespace != "" {
		if err := validateK8sSegment(namespace, "namespace"); err != nil {
			return []types.K8sPodSummary{}, err
		}
		k8sPath = "/api/v1/namespaces/" + url.PathEscape(namespace) + "/pods"
	}
	raw, err := s.k8sRequest(ctx, ep, http.MethodGet, k8sPath)
	if err != nil {
		return []types.K8sPodSummary{}, err
	}
	var res struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				NodeName   string `json:"nodeName"`
				Containers []struct {
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
			Status struct {
				Phase             string `json:"phase"`
				PodIP             string `json:"podIP"`
				ContainerStatuses []struct {
					Ready        bool `json:"ready"`
					RestartCount int  `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return []types.K8sPodSummary{}, err
	}
	out := make([]types.K8sPodSummary, 0, len(res.Items))
	for _, it := range res.Items {
		imgs := make([]string, 0, len(it.Spec.Containers))
		for _, c := range it.Spec.Containers {
			if c.Image != "" {
				imgs = append(imgs, c.Image)
			}
		}
		restarts, ready := 0, 0
		for _, cs := range it.Status.ContainerStatuses {
			restarts += cs.RestartCount
			if cs.Ready {
				ready++
			}
		}
		out = append(out, types.K8sPodSummary{
			Name:            it.Metadata.Name,
			Namespace:       it.Metadata.Namespace,
			Phase:           it.Status.Phase,
			NodeName:        it.Spec.NodeName,
			PodIP:           it.Status.PodIP,
			Restarts:        restarts,
			ReadyContainers: ready,
			TotalContainers: len(it.Spec.Containers),
			Images:          imgs,
			CreatedAt:       it.Metadata.CreationTimestamp,
		})
	}
	return out, nil
}

// ListK8sDeployments lists Kubernetes deployments across all namespaces or a specific namespace.
func (s *Service) ListK8sDeployments(ctx context.Context, ep *types.Endpoint, namespace string) ([]types.K8sDeploymentSummary, error) {
	k8sPath := "/apis/apps/v1/deployments"
	if namespace = strings.TrimSpace(namespace); namespace != "" {
		if err := validateK8sSegment(namespace, "namespace"); err != nil {
			return []types.K8sDeploymentSummary{}, err
		}
		k8sPath = "/apis/apps/v1/namespaces/" + url.PathEscape(namespace) + "/deployments"
	}
	raw, err := s.k8sRequest(ctx, ep, http.MethodGet, k8sPath)
	if err != nil {
		return []types.K8sDeploymentSummary{}, err
	}
	var res struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Replicas *int `json:"replicas"`
				Template struct {
					Spec struct {
						Containers []struct {
							Image string `json:"image"`
						} `json:"containers"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
			Status struct {
				ReadyReplicas     int `json:"readyReplicas"`
				AvailableReplicas int `json:"availableReplicas"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return []types.K8sDeploymentSummary{}, err
	}
	out := make([]types.K8sDeploymentSummary, 0, len(res.Items))
	for _, it := range res.Items {
		imgs := make([]string, 0, len(it.Spec.Template.Spec.Containers))
		for _, c := range it.Spec.Template.Spec.Containers {
			if c.Image != "" {
				imgs = append(imgs, c.Image)
			}
		}
		replicas := 1
		if it.Spec.Replicas != nil {
			replicas = *it.Spec.Replicas
		}
		out = append(out, types.K8sDeploymentSummary{
			Name:              it.Metadata.Name,
			Namespace:         it.Metadata.Namespace,
			Replicas:          replicas,
			ReadyReplicas:     it.Status.ReadyReplicas,
			AvailableReplicas: it.Status.AvailableReplicas,
			Images:            imgs,
			CreatedAt:         it.Metadata.CreationTimestamp,
		})
	}
	return out, nil
}

// GetK8sPodLogs fetches tailed container logs for a Kubernetes pod and redacts any Vault secrets.
func (s *Service) GetK8sPodLogs(ctx context.Context, ep *types.Endpoint, namespace, podName, tail string) (string, error) {
	if err := validateK8sSegment(namespace, "namespace"); err != nil {
		return "", err
	}
	if err := validateK8sSegment(podName, "pod"); err != nil {
		return "", err
	}
	tailLines := 200
	if n, err := strconv.Atoi(tail); err == nil && n > 0 && n <= 5000 {
		tailLines = n
	}
	k8sPath := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/log?tailLines=%d", url.PathEscape(namespace), url.PathEscape(podName), tailLines)
	raw, err := s.k8sRequest(ctx, ep, http.MethodGet, k8sPath)
	if err != nil {
		return "", err
	}
	logs := string(raw)
	if s.vault != nil {
		logs = s.vault.Redactor().Redact(logs)
	}
	return logs, nil
}

// ScaleK8sDeployment scales a Kubernetes Deployment via the /scale subresource (0..100 replicas).
func (s *Service) ScaleK8sDeployment(ctx context.Context, ep *types.Endpoint, namespace, name string, replicas int) error {
	if err := validateK8sSegment(namespace, "namespace"); err != nil {
		return err
	}
	if err := validateK8sSegment(name, "deployment"); err != nil {
		return err
	}
	if replicas < 0 || replicas > 100 {
		return fmt.Errorf("replicas must be between 0 and 100 (got %d)", replicas)
	}
	k8sPath := fmt.Sprintf("/apis/apps/v1/namespaces/%s/deployments/%s/scale", url.PathEscape(namespace), url.PathEscape(name))
	payload := []byte(fmt.Sprintf(`{"spec":{"replicas":%d}}`, replicas))
	_, err := s.k8sRequestWithBody(ctx, ep, http.MethodPatch, k8sPath, "application/merge-patch+json", payload)
	return err
}

// DeleteK8sPod deletes (restarts controller-managed) Kubernetes pod cleanly.
func (s *Service) DeleteK8sPod(ctx context.Context, ep *types.Endpoint, namespace, podName string) error {
	if err := validateK8sSegment(namespace, "namespace"); err != nil {
		return err
	}
	if err := validateK8sSegment(podName, "pod"); err != nil {
		return err
	}
	k8sPath := fmt.Sprintf("/api/v1/namespaces/%s/pods/%s", url.PathEscape(namespace), url.PathEscape(podName))
	_, err := s.k8sRequest(ctx, ep, http.MethodDelete, k8sPath)
	return err
}

// ListK8sServices lists Kubernetes services across all namespaces or a single namespace.
func (s *Service) ListK8sServices(ctx context.Context, ep *types.Endpoint, namespace string) ([]types.K8sServiceSummary, error) {
	k8sPath := "/api/v1/services"
	if namespace = strings.TrimSpace(namespace); namespace != "" {
		if err := validateK8sSegment(namespace, "namespace"); err != nil {
			return []types.K8sServiceSummary{}, err
		}
		k8sPath = "/api/v1/namespaces/" + url.PathEscape(namespace) + "/services"
	}
	raw, err := s.k8sRequest(ctx, ep, http.MethodGet, k8sPath)
	if err != nil {
		return []types.K8sServiceSummary{}, err
	}
	var res struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				Namespace         string `json:"namespace"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Spec struct {
				Type      string `json:"type"`
				ClusterIP string `json:"clusterIP"`
				Ports     []struct {
					Port       int    `json:"port"`
					TargetPort any    `json:"targetPort"`
					NodePort   int    `json:"nodePort"`
					Protocol   string `json:"protocol"`
				} `json:"ports"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return []types.K8sServiceSummary{}, err
	}
	out := make([]types.K8sServiceSummary, 0, len(res.Items))
	for _, it := range res.Items {
		ports := make([]string, 0, len(it.Spec.Ports))
		for _, p := range it.Spec.Ports {
			proto := p.Protocol
			if proto == "" {
				proto = "TCP"
			}
			entry := fmt.Sprintf("%d", p.Port)
			if p.TargetPort != nil && fmt.Sprintf("%v", p.TargetPort) != "" && fmt.Sprintf("%v", p.TargetPort) != entry {
				entry += fmt.Sprintf("->%v", p.TargetPort)
			}
			if p.NodePort > 0 {
				entry += fmt.Sprintf(":%d", p.NodePort)
			}
			entry += "/" + proto
			ports = append(ports, entry)
		}
		out = append(out, types.K8sServiceSummary{
			Name:      it.Metadata.Name,
			Namespace: it.Metadata.Namespace,
			Type:      it.Spec.Type,
			ClusterIP: it.Spec.ClusterIP,
			Ports:     ports,
			CreatedAt: it.Metadata.CreationTimestamp,
		})
	}
	return out, nil
}

type k8sResourceTarget struct {
	clusterScoped bool
	prefix        string // e.g. "/api/v1" or "/apis/apps/v1"
	plural        string // e.g. "deployments"
}

var allowedK8sApplyKinds = map[string]k8sResourceTarget{
	"Namespace":   {clusterScoped: true, prefix: "/api/v1", plural: "namespaces"},
	"ConfigMap":   {prefix: "/api/v1", plural: "configmaps"},
	"Service":     {prefix: "/api/v1", plural: "services"},
	"Pod":         {prefix: "/api/v1", plural: "pods"},
	"Deployment":  {prefix: "/apis/apps/v1", plural: "deployments"},
	"StatefulSet": {prefix: "/apis/apps/v1", plural: "statefulsets"},
	"Ingress":     {prefix: "/apis/networking.k8s.io/v1", plural: "ingresses"},
	"CronJob":     {prefix: "/apis/batch/v1", plural: "cronjobs"},
}

// ApplyK8sManifest parses multi-document Kubernetes YAML manifests and creates or updates each vetted resource.
func (s *Service) ApplyK8sManifest(ctx context.Context, ep *types.Endpoint, defaultNamespace, manifestYAML string) ([]types.K8sApplyResult, error) {
	if strings.TrimSpace(manifestYAML) == "" {
		return nil, fmt.Errorf("manifest_yaml is required")
	}
	defaultNS := strings.TrimSpace(defaultNamespace)
	if defaultNS == "" {
		defaultNS = "default"
	}

	dec := yaml.NewDecoder(strings.NewReader(manifestYAML))
	results := make([]types.K8sApplyResult, 0)
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse kubernetes YAML: %w", err)
		}
		if len(doc) == 0 {
			continue
		}
		kind, _ := doc["kind"].(string)
		target, ok := allowedK8sApplyKinds[kind]
		if !ok {
			return nil, fmt.Errorf("unsupported kubernetes kind %q (allowed: Namespace, ConfigMap, Service, Pod, Deployment, StatefulSet, Ingress, CronJob)", kind)
		}
		meta, _ := doc["metadata"].(map[string]any)
		if meta == nil {
			return nil, fmt.Errorf("kubernetes %s is missing metadata", kind)
		}
		name, _ := meta["name"].(string)
		if err := validateK8sSegment(name, "name"); err != nil {
			return nil, err
		}
		var ns, collectionPath string
		if target.clusterScoped {
			collectionPath = fmt.Sprintf("%s/%s", target.prefix, target.plural)
		} else {
			ns, _ = meta["namespace"].(string)
			ns = strings.TrimSpace(ns)
			if ns == "" {
				ns = defaultNS
				meta["namespace"] = ns
			}
			if err := validateK8sSegment(ns, "namespace"); err != nil {
				return nil, err
			}
			collectionPath = fmt.Sprintf("%s/namespaces/%s/%s", target.prefix, url.PathEscape(ns), target.plural)
		}
		payload, merr := json.Marshal(doc)
		if merr != nil {
			return nil, fmt.Errorf("marshal %s %q to JSON: %w", kind, name, merr)
		}
		action := "created"
		if _, cerr := s.k8sRequestWithBody(ctx, ep, http.MethodPost, collectionPath, "application/json", payload); cerr != nil {
			errMsg := cerr.Error()
			if strings.Contains(errMsg, "409") || strings.Contains(strings.ToLower(errMsg), "already exists") {
				itemPath := collectionPath + "/" + url.PathEscape(name)
				_, perr := s.k8sRequestWithBody(ctx, ep, http.MethodPatch, itemPath+"?fieldManager=compose-seaport", "application/merge-patch+json", payload)
				if perr != nil {
					perrMsg := perr.Error()
					if strings.Contains(perrMsg, "404") || strings.Contains(perrMsg, "405") || strings.Contains(perrMsg, "415") {
						putPayload := payload
						if curRaw, gerr := s.k8sRequest(ctx, ep, http.MethodGet, itemPath); gerr == nil {
							var curObj map[string]any
							if json.Unmarshal(curRaw, &curObj) == nil {
								if curMeta, ok := curObj["metadata"].(map[string]any); ok {
									if rv, ok := curMeta["resourceVersion"].(string); ok && rv != "" {
										meta["resourceVersion"] = rv
										if updatedBytes, umErr := json.Marshal(doc); umErr == nil {
											putPayload = updatedBytes
										}
									}
								}
							}
						}
						if _, uerr := s.k8sRequestWithBody(ctx, ep, http.MethodPut, itemPath, "application/json", putPayload); uerr != nil {
							return nil, fmt.Errorf("update %s %q: %w", kind, name, uerr)
						}
					} else {
						return nil, fmt.Errorf("update %s %q: %w", kind, name, perr)
					}
				}
				action = "updated"
			} else {
				return nil, fmt.Errorf("create %s %q: %w", kind, name, cerr)
			}
		}
		results = append(results, types.K8sApplyResult{
			Kind:      kind,
			Namespace: ns,
			Name:      name,
			Action:    action,
		})
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no kubernetes resources found in manifest_yaml")
	}
	return results, nil
}
