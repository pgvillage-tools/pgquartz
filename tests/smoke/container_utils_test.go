package smoke_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	apiv1 "github.com/pgvillage-tools/orion/api/v1"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/etcd"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	orionImageRepo = "ghcr.io/pgvillage-tools/orion"
	orionModule    = "github.com/pgvillage-tools/orion"
	goModPath      = "../../go.mod"
	etcdImage      = "quay.io/coreos/etcd:v3.6.7"
	// sentinelInitialSpecPath is the initial cluster spec in the sentinel container (like orion's own e2e tests)
	sentinelInitialSpecPath = "/etc/orion/initial-cluster-spec.json"
	// sentinelInitialSpecMode makes the spec readable for the sentinel, which doesn't run as root
	sentinelInitialSpecMode = 0o644
	proxyInternalPort       = 25432
	keeperInternalPort      = 5432
	pgUser                  = "postgres"
	pgDatabase              = "postgres"
)

// orionVersion returns the version of the orion module in go.mod. The orion images are pinned to it, so that they
// match the api client of the tests (latest moves with every orion release). go test runs in the package directory.
func orionVersion() string {
	data, err := os.ReadFile(goModPath)
	if err != nil {
		panic(fmt.Sprintf("reading %s: %v", goModPath, err))
	}
	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == orionModule {
			return fields[1]
		}
	}
	panic(fmt.Sprintf("no %s in %s", orionModule, goModPath))
}

func runEtcd(
	ctx context.Context,
	etcdImage string,
	nw *testcontainers.DockerNetwork,
) (
	cnt *etcd.EtcdContainer,
	ep string,
	err error,
) {
	// setup etcd
	etcdContainer, startErr := etcd.Run(ctx,
		etcdImage,
		network.WithNetwork([]string{"etcd"}, nw),
		etcd.WithAdditionalArgs(
			"--advertise-client-urls", "http://etcd:2379",
			"--initial-advertise-peer-urls", "http://etcd:2380",
			"--initial-cluster", "default=http://etcd:2380",
		),
	)
	if startErr != nil {
		return nil, "", startErr
	}
	ips, ipErr := etcdContainer.ContainerIPs(ctx)
	if ipErr != nil {
		return nil, "", ipErr
	}
	return etcdContainer, fmt.Sprintf("http://%s:2379", ips[0]), nil
}

func runKeeper(
	ctx context.Context,
	etcdEndpoints string,
	nw *testcontainers.DockerNetwork,
	aliasses map[string][]string,
	settings map[string]string,
) (testcontainers.Container, error) {
	pgVersion := os.Getenv("PGVERSION")
	if pgVersion == "" {
		pgVersion = "18"
	}
	envSettings := map[string]string{
		"ORIONKEEPER_STORE_ENDPOINTS": etcdEndpoints,
		"ORIONKEEPER_LOG_LEVEL":       "debug",
		// PostgreSQL without certificates: from the orion release after v0.3.0 on, the keepers otherwise wait for a
		// certificate signed with orion-cli pki sign. v0.3.0 doesn't know the setting and ignores it. TLS: #49.
		"ORIONKEEPER_PG_TLS": "false",
	}
	for k, v := range settings {
		k = fmt.Sprintf("ORIONKEEPER_%s",
			strings.ReplaceAll(strings.ToUpper(k), "-", "_"))
		envSettings[k] = v
	}
	image := fmt.Sprintf("%s/keeper:%s-%s", orionImageRepo, pgVersion, orionVersion())
	fmt.Fprintf(GinkgoWriter, "DEBUG - Keeper image: %s", image)
	return testcontainers.GenericContainer(
		ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Env:            envSettings,
				Image:          image,
				Networks:       []string{nw.Name},
				NetworkAliases: aliasses,
				WaitingFor: wait.ForLog(
					"postgres hba entries not changed"),
			},
			Started: true,
		})
}

// runSentinel starts the sentinel, which creates the cluster with initialSpec when it isn't initialized yet
func runSentinel(
	ctx context.Context,
	etcdEndpoints string,
	nw *testcontainers.DockerNetwork,
	initialSpec *apiv1.Spec,
) (testcontainers.Container, error) {
	spec, err := json.Marshal(initialSpec)
	if err != nil {
		return nil, fmt.Errorf("marshaling the initial cluster spec: %w", err)
	}
	image := fmt.Sprintf("%s/sentinel:%s", orionImageRepo, orionVersion())
	return testcontainers.GenericContainer(
		ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Env: map[string]string{
					"ORIONSENTINEL_STORE_ENDPOINTS":      etcdEndpoints,
					"ORIONSENTINEL_LOG_LEVEL":            "debug",
					"ORIONSENTINEL_INITIAL_CLUSTER_SPEC": sentinelInitialSpecPath,
				},
				Files: []testcontainers.ContainerFile{{
					Reader:            bytes.NewReader(spec),
					ContainerFilePath: sentinelInitialSpecPath,
					FileMode:          sentinelInitialSpecMode,
				}},
				Networks:   []string{nw.Name},
				ExtraHosts: []string{},
				Image:      image,
			},
			Started: true,
		})
}

func runProxy(
	ctx context.Context,
	etcdEndpoints string,
	nw *testcontainers.DockerNetwork,
	aliasses map[string][]string,
) (testcontainers.Container, error) {
	envSettings := map[string]string{
		"ORIONPROXY_STORE_ENDPOINTS": etcdEndpoints,
		"ORIONPROXY_LOG_LEVEL":       "debug",
	}
	image := fmt.Sprintf("%s/proxy:%s", orionImageRepo, orionVersion())
	return testcontainers.GenericContainer(
		ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Env:            envSettings,
				Image:          image,
				Networks:       []string{nw.Name},
				NetworkAliases: aliasses,
				WaitingFor: wait.ForLog(
					"proxying to master address"),
				// WaitingFor: wait.ForListeningPort(
				//     nat.Port(fmt.Sprintf("%d/tcp", proxyPort))),
			},
			Started: true,
		})
}
