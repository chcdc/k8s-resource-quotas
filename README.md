# kubectl resource-quota

A kubectl plugin that checks how much of each ResourceQuota is in use. Run it in a terminal to see the numbers, or in a pipeline to fail when usage passes a limit.

```
$ kubectl resource-quota -n prod
Name:       compute
Namespace:  prod

RESOURCE        USED    HARD   PERCENTAGE
limits.memory   7Gi     8Gi    87.5%
pods            9       10     90.0%
requests.cpu    1500m   4      37.5%
```

It reads the current usage from the cluster. It does not read manifests or predict whether a new deployment fits.

## Install

Download the archive for your platform from the [releases page](https://github.com/chcdc/k8s-resource-quotas/releases), extract it, and put the binary in your `PATH` as `kubectl-resource_quota`. The underscore matters: kubectl splits plugin names on dashes, and accepts the underscore as a dash in the command.

On Linux, from v0.2.0 on (for ARM, use `linux-arm64` in `FILE`):

```bash
VERSION=v0.2.0
FILE=kubectl-resource_quota-linux-amd64
curl -fsSLO "https://github.com/chcdc/k8s-resource-quotas/releases/download/${VERSION}/${FILE}.tar.gz"
curl -fsSLO "https://github.com/chcdc/k8s-resource-quotas/releases/download/${VERSION}/checksums.txt"
sha256sum --ignore-missing -c checksums.txt
tar -xzf "${FILE}.tar.gz"
sudo install -m 0755 "${FILE}" /usr/local/bin/kubectl-resource_quota
```

To build from source, run `make install` with the Go version in `go.mod`. It copies the binary to the same directory as `go install`; set `INSTALL_DIR` to use another one.

## Usage

```bash
kubectl resource-quota                           # namespace of the current context
kubectl resource-quota -n team-a,team-b          # one or more namespaces
kubectl resource-quota -A                        # every namespace
kubectl resource-quota -n prod -o json           # JSON on stdout
kubectl resource-quota -n prod --fail-above 85   # exit 2 above 85%
```

| Flag | Description |
|---|---|
| `-n`, `--namespaces` | Comma-separated namespaces. Default: namespace of the context |
| `-A`, `--all-namespaces` | Every namespace. Cannot be combined with `-n` |
| `--resources` | Comma-separated resources to show and check, as named in the quota. Default: all |
| `-o`, `--output` | `table` (default) or `json` |
| `--fail-above` | Exit with code 2 if any resource is above this percentage. Needs `-n` or `-A` |
| `--context` | Kubeconfig context |
| `--kubeconfig` | Kubeconfig path. Default: `$KUBECONFIG`, then `~/.kube/config` |

### Exit codes

| Code | Meaning |
|---|---|
| 0 | All quotas were read and none is above `--fail-above` |
| 1 | Invalid usage, a namespace could not be read, or `--fail-above` could not check everything it was asked to |
| 2 | At least one resource is above `--fail-above` |

If both 1 and 2 apply, the exit code is 1, because the check is incomplete.

`--fail-above` exits 1 when:

- a namespace given in `-n` has no quota. The API returns an empty list for a namespace that does not exist, so a typo would otherwise pass.
- a resource given in `--resources` is not in any quota, or a namespace given in `-n` has none of them.
- the usage of a quota is not computed yet. Kubernetes fills it in shortly after the quota is created or changed.

Without `--fail-above`, these cases print a notice and exit 0.

A resource with a hard limit of zero and something in use has no percentage. It shows as `n/a` (`null` in JSON) and always counts as above the limit.

### Choosing resources

Some limits are meant to be fully used, such as `services.loadbalancers: 1` with one load balancer. Name the resources to check, or that quota will always fail:

```bash
kubectl resource-quota -n prod --fail-above 85 --resources limits.memory,requests.cpu
```

### JSON

```json
{
  "quotas": [
    {
      "name": "compute",
      "namespace": "prod",
      "usages": [
        {
          "resource": "pods",
          "used": "9",
          "hard": "10",
          "percentage": 90
        }
      ]
    }
  ]
}
```

Notices and errors go to stderr. To list what is above 80%:

```bash
kubectl resource-quota -A -o json |
  jq -r '.quotas[] | .namespace as $ns | .usages[] | select(.percentage == null or .percentage > 80) | "\($ns) \(.resource)"'
```

## CI

Both examples assume the plugin is installed on the runner and `KUBECONFIG` points to a kubeconfig file with the permissions listed under [RBAC](#rbac).

GitHub Actions:

```yaml
- name: Check resource quota
  run: kubectl resource-quota -n prod --fail-above 85
```

Azure DevOps:

```yaml
- script: kubectl resource-quota -n prod --fail-above 85
  displayName: Check resource quota
  env:
    KUBECONFIG: $(kubeconfig.secureFilePath)
```

In the Azure DevOps example, `kubeconfig` is the `name` of an earlier `DownloadSecureFile@1` task.

## RBAC

The plugin only needs to list ResourceQuotas:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: resource-quota-reader
  namespace: prod
rules:
- apiGroups: [""]
  resources: ["resourcequotas"]
  verbs: ["list"]
```

Bind it to the pipeline's user or service account with a RoleBinding. For `-A`, use a ClusterRole with the same rule and a ClusterRoleBinding.

## Development

```bash
make check   # fmt, staticcheck, vet and tests
```

## License

See [LICENSE](LICENSE).
