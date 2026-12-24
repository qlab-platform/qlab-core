package platform

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/cli-runtime/pkg/genericclioptions"
)

//go:embed cnpg.tgz
var archive []byte

const operator = "cnpg"

func ensureOperator(ctx context.Context, apply bool) (bool, error) {
	flags := genericclioptions.NewConfigFlags(false)
	*flags.KubeConfig = kubeconfig
	*flags.Namespace = system
	var cfg action.Configuration
	if err := cfg.Init(flags, system, "secret", func(string, ...interface{}) {}); err != nil {
		return false, err
	}
	chart, err := loader.LoadArchive(bytes.NewReader(archive))
	if err != nil {
		return false, err
	}
	rel, err := action.NewGet(&cfg).Run(operator)
	missing := errors.Is(err, driver.ErrReleaseNotFound)
	if !missing {
		if err != nil {
			return false, err
		}
		if rel.Chart.Metadata.Name != chart.Metadata.Name || rel.Chart.Metadata.Version != chart.Metadata.Version {
			return false, fmt.Errorf("conflicting Helm release %s", operator)
		}
		if rel.Info.Status == release.StatusDeployed {
			return false, nil
		}
		if rel.Info.Status != release.StatusFailed {
			return false, fmt.Errorf("release %s is %s", operator, rel.Info.Status)
		}
	}
	if !apply {
		return true, nil
	}
	values := map[string]any{"fullnameOverride": operator}
	if missing {
		a := action.NewInstall(&cfg)
		a.ReleaseName = operator
		a.Namespace = system
		a.Wait = true
		a.Timeout = 8 * time.Minute
		_, err = a.RunWithContext(ctx, chart, values)
	} else {
		a := action.NewUpgrade(&cfg)
		a.Namespace = system
		a.Wait = true
		a.Timeout = 8 * time.Minute
		_, err = a.RunWithContext(ctx, operator, chart, values)
	}
	return true, err
}
