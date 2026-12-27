// The only script chaosctl runs (design §15.6). Everything it needs comes from
// the adapter, k6.go; nobody can add to it.
import http from 'k6/http';
import { sleep } from 'k6';

const workers = parseInt(__ENV.WORKERS, 10);
const stages = JSON.parse(__ENV.STAGES);
const total = stages.reduce((ms, s) => ms + parseInt(s.duration, 10), 0);

export const options = {
  discardResponseBodies: true,
  // An allowed address must not be able to send the traffic elsewhere.
  maxRedirects: 0,
  scenarios: {
    traffic: {
      executor: 'ramping-arrival-rate',
      startRate: 0,
      timeUnit: '1s',
      preAllocatedVUs: workers,
      maxVUs: workers,
      gracefulStop: '0s',
      stages,
    },
    // k6 ends when there is nothing left to send. After a rush the rate is 0, but
    // the stream has to last as long as its stages.
    stay: { executor: 'per-vu-iterations', vus: 1, iterations: 1, maxDuration: `${total}ms`, gracefulStop: '0s', exec: 'stay' },
  },
};

export function stay() {
  sleep(total / 1000);
}

export default function () {
  http.get(__ENV.TARGET, { timeout: `${__ENV.TIMEOUT_MS}ms` });
}
