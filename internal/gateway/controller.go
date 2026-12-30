package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func Control(namespace, heartbeat string, loadNodes func() (map[string]Node, error), loadRoutes func() (map[string]Target, error)) error {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return err
	}
	cfg.Timeout = 10 * time.Second
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}

	for {
		err := func() error {
			nodes, err := loadNodes()
			if err != nil {
				return err
			}
			routes, err := loadRoutes()
			if err != nil {
				return err
			}
			b, err := json.Marshal(Snapshot{Nodes: nodes, Routes: routes, Until: time.Now().UTC().Add(150 * time.Second)})
			if err != nil {
				return err
			}
			patch, err := json.Marshal(M{"data": M{"snapshot": string(b)}})
			if err != nil {
				return err
			}
			if _, err = client.CoreV1().ConfigMaps(namespace).Patch(context.Background(), RouteMap, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
				return err
			}
			return os.WriteFile(heartbeat, []byte("ready"), 0600)
		}()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gateway policy:", err)
		}
		time.Sleep(20 * time.Second)
	}
}
