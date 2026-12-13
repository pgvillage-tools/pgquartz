package smoke_test

import (
	"context"
	"fmt"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/etcd"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	orionImageRepo     = "ghcr.io/pgvillage-tools/orion"
	orionModule        = "github.com/pgvillage-tools/orion"
	goModPath          = "../../go.mod"
	etcdImage          = "quay.io/coreos/etcd:v3.6.7"
	apiInternalPort    = 8080
	proxyInternalPort  = 25432
	keeperInternalPort = 5432
	pgUser             = "postgres"
	pgDatabase         = "postgres"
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

func runSentinel(
	ctx context.Context,
	etcdEndpoints string,
	nw *testcontainers.DockerNetwork,
) (testcontainers.Container, error) {
	image := fmt.Sprintf("%s/sentinel:%s", orionImageRepo, orionVersion())
	return testcontainers.GenericContainer(
		ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Env: map[string]string{
					"ORIONSENTINEL_STORE_ENDPOINTS": etcdEndpoints,
					"ORIONSENTINEL_LOG_LEVEL":       "debug",
				},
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

func runAPI(
	ctx context.Context,
	etcdEndpoints string,
	nw *testcontainers.DockerNetwork,
	aliasses map[string][]string,
) (testcontainers.Container, error) {
	envSettings := map[string]string{
		"ORIONAPI_STORE_ENDPOINTS": etcdEndpoints,
		"ORIONAPI_LOG_LEVEL":       "debug",
	}
	image := fmt.Sprintf("%s/api:%s", orionImageRepo, orionVersion())
	return testcontainers.GenericContainer(
		ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Env:            envSettings,
				Image:          image,
				Networks:       []string{nw.Name},
				NetworkAliases: aliasses,
				WaitingFor: wait.ForLog(
					"server ready"),
				// WaitingFor: wait.ForListeningPort(
				//     nat.Port(fmt.Sprintf("%d/tcp", proxyPort))),
			},
			Started: true,
		})
}
