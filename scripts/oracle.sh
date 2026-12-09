#!/bin/sh
# Runs tests/oracle_test.go against a real kube-apiserver: downloads the
# envtest binaries (etcd, kube-apiserver, kubectl) for this machine, checks
# their SHA-512, starts etcd and kube-apiserver with the LimitRanger and
# ResourceQuota admission plugins on local ports, runs the test, and stops
# them. It needs curl, openssl and tar. Nothing runs outside a temp folder.
set -eu
version=v1.37.0
os=$(go env GOOS)
arch=$(go env GOARCH)
case "$os-$arch" in
linux-amd64) sum=1d1c453633b72c161a5d5a886cde7ac850be1a2ac796a9e1d4ffacacc64868295bdd2d57aa66cd0c158f5ce510f5dfe3fbc61ac21bd3dcfb875bd70658aa663a ;;
linux-arm64) sum=ae6a670502988200b0131c943758cfd3d3a58cf4e6247ef7f0e6a6467f1cd9a333c802e86101f0446b1b92a0e327387224e1e44fe1a4693da0929c6e529cfe9a ;;
darwin-amd64) sum=19a2a5376a8aa57a7b25ec5198834db29bf2ba0d6ff572d7f45ba683b13fb14c3ebec8069e92db66c39f1c7a9cff1bc2be879e2aacdc9fa8b8a7e861959bdf7b ;;
darwin-arm64) sum=fb38cfacdd71b5e97a4d4cceac861af5f55069cf783f0e49cf181bfc32eb3e557c2091a534dc5d38f1b92c5ba142bc1979f215a5385b3630ea6a661be6fa161b ;;
*) echo "oracle.sh: no envtest binaries pinned for $os-$arch" >&2; exit 2 ;;
esac
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/quotagap-oracle.XXXXXX")
pids=""
cleanup() {
	for p in $pids; do kill "$p" 2>/dev/null || true; done
	n=0
	while [ $n -lt 10 ]; do
		alive=""
		for p in $pids; do kill -0 "$p" 2>/dev/null && alive=1; done
		[ -z "$alive" ] && break
		sleep 1
		n=$((n + 1))
	done
	for p in $pids; do kill -9 "$p" 2>/dev/null || true; done
	rm -rf "$work"
}
trap cleanup EXIT INT TERM
cd "$work"
tarball="envtest-$version-$os-$arch.tar.gz"
curl -fsSL -o "$tarball" "https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-$version/$tarball"
if command -v sha512sum > /dev/null; then got=$(sha512sum "$tarball" | cut -d' ' -f1); else got=$(shasum -a 512 "$tarball" | cut -d' ' -f1); fi
if [ "$got" != "$sum" ]; then
	echo "oracle.sh: SHA-512 of $tarball doesn't match" >&2
	exit 1
fi
tar xzf "$tarball"
bin="$work/controller-tools/envtest"
openssl genrsa -out sa.key 2048 2> /dev/null
openssl rsa -in sa.key -pubout -out sa.pub 2> /dev/null
token=$(openssl rand -hex 16)
echo "$token,oracle,1,\"system:masters\"" > tokens.csv
etcd_port=${ORACLE_ETCD_PORT:-23790}
api_port=${ORACLE_API_PORT:-26443}
"$bin/etcd" --data-dir etcd-data --listen-client-urls "http://127.0.0.1:$etcd_port" \
	--advertise-client-urls "http://127.0.0.1:$etcd_port" --listen-peer-urls "http://127.0.0.1:$((etcd_port + 1))" > etcd.log 2>&1 &
pids="$pids $!"
"$bin/kube-apiserver" --etcd-servers "http://127.0.0.1:$etcd_port" --secure-port "$api_port" --bind-address 127.0.0.1 \
	--cert-dir "$work/certs" --service-account-key-file sa.pub --service-account-signing-key-file sa.key \
	--service-account-issuer https://kubernetes.default.svc --token-auth-file tokens.csv --authorization-mode RBAC \
	--enable-admission-plugins LimitRanger,ResourceQuota --service-cluster-ip-range 10.0.0.0/24 > apiserver.log 2>&1 &
pids="$pids $!"
cat > kubectl.sh <<KC
#!/bin/sh
exec "$bin/kubectl" --server "https://127.0.0.1:$api_port" --token "$token" --insecure-skip-tls-verify "\$@"
KC
chmod +x kubectl.sh
i=0
until ./kubectl.sh get --raw /readyz > /dev/null 2>&1; do
	i=$((i + 1))
	if [ $i -gt 60 ]; then
		echo "oracle.sh: kube-apiserver didn't become ready" >&2
		tail -20 apiserver.log >&2
		exit 1
	fi
	sleep 1
done
cd "$root"
QUOTAGAP_KUBECTL="$work/kubectl.sh" go test -count=1 -v -run TestOracle ./tests
