// Gives the cluster agent of examples/server its own access to the local kind
// cluster: the ServiceAccount of examples/kubernetes/rbac.yaml, not the admin.
//
//   node scripts/cluster-agent.mjs
//
// Writes examples/server/cluster.kubeconfig (git-ignored, valid for 30 days: run
// it again after that). Works only on the context kind-chaos, whatever the
// current context is.
import { execFileSync } from 'node:child_process';
import { chmodSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const context = 'kind-chaos';
const root = fileURLToPath(new URL('..', import.meta.url));
const file = root + 'examples/server/cluster.kubeconfig';

function fail(why) {
  console.error('cluster-agent: ' + why);
  process.exit(1);
}
if (process.argv.length > 2) fail('takes no arguments: it only works on ' + context);

const kubectl = (...args) => execFileSync('kubectl', ['--context', context, ...args], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] });

const view = JSON.parse(kubectl('config', 'view', '--raw', '--minify', '-o', 'json'));
const cluster = view.clusters[0].cluster;
// A context can be given any name. kind always listens on this machine.
if (!['127.0.0.1', 'localhost', '[::1]'].includes(new URL(cluster.server).hostname)) {
  fail(`${context} points to ${cluster.server}, which is not this machine`);
}
kubectl('apply', '-f', root + 'examples/kubernetes/rbac.yaml');
const token = kubectl('-n', 'payments', 'create', 'token', 'chaosctl', '--duration', '720h').trim();
const config = {
  apiVersion: 'v1',
  kind: 'Config',
  clusters: [{ name: 'chaos', cluster: { server: 'https://chaos-control-plane:6443', 'certificate-authority-data': cluster['certificate-authority-data'] } }],
  users: [{ name: 'chaosctl', user: { token } }],
  contexts: [{ name: 'chaos-agent', context: { cluster: 'chaos', user: 'chaosctl', namespace: 'payments' } }],
  'current-context': 'chaos-agent',
};
writeFileSync(file, JSON.stringify(config, null, 2), { mode: 0o600 });
chmodSync(file, 0o600); // also when the file was there already
console.log('wrote examples/server/cluster.kubeconfig, valid for 30 days');
