import { faultFields } from './fault-fields';
import { Environment, Plugin } from './model';

const env: Environment = {
  name: 'mesh',
  maxConcurrentRuns: 1,
  proxies: ['orders', 'users'],
  allowedFaults: ['x'],
  services: [{ name: 'pay', namespace: 'shop', selector: { app: 'pay' } }],
  agents: [],
  agentConnected: true,
  limits: { maxDuration: '10m0s', maxBlastRadiusPercent: 50, maxTargets: 3 },
};
const plugin: Plugin = {
  allowed: true,
  info: {
    name: 'x',
    targetKind: 'toxiproxy',
    description: '',
    usesBlastRadius: false,
    params: [
      { name: 'proxy', type: 'string', required: true, description: 'Which' },
      { name: 'latencyMs', type: 'int', required: true, description: 'How much', min: 1, max: 60000 },
      { name: 'toxicity', type: 'float', required: false, default: '1.0', description: 'Share', min: 0, max: 1 },
      { name: 'stream', type: 'string', required: false, default: 'downstream', description: 'Way', options: ['downstream', 'upstream'] },
      { name: 'force', type: 'bool', required: false, description: 'Really' },
      { name: 'note', type: 'string', required: false, description: 'Text' },
    ],
  },
};

describe('fault form', () => {
  it('offers the proxies of the environment and the options of the plugin', () => {
    const [proxy, , , stream] = faultFields(plugin, env, false);
    expect(proxy.props?.options).toEqual([
      { value: 'orders', label: 'orders' },
      { value: 'users', label: 'users' },
    ]);
    // Not choosing is a choice of its own: nothing is written into the experiment.
    expect((stream.props?.options as unknown[])[0]).toEqual({ value: undefined, label: 'Default (downstream)' });
  });

  it('takes limits, kinds and defaults from the plugin', () => {
    const f = faultFields(plugin, env, false);
    expect(f.map((x) => x.type)).toEqual(['native-select', 'input', 'input', 'native-select', 'checkbox', 'input']);
    expect(f[1].props).toMatchObject({ type: 'number', min: 1, max: 60000, step: 1, required: true, disabled: false });
    expect(f[2].props?.description).toBe('Share. Default: 1.0');
    expect(f.some((x) => 'defaultValue' in x)).toBe(false);
  });

  it('offers the services of the environment as the other service', () => {
    const p = { name: 'otherService', type: 'service', required: true, description: 'Who' };
    const [other] = faultFields({ ...plugin, info: { ...plugin.info, params: [p] } }, env, false);
    expect(other.type).toBe('native-select');
    expect(other.props?.options).toEqual([{ value: 'pay', label: 'pay' }]);
  });

  it('is read-only for people who may not change it', () => {
    expect(faultFields(plugin, env, true).every((x) => x.props?.disabled)).toBe(true);
  });
});
