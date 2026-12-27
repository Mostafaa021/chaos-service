import { FormlyFieldConfig } from '@ngx-formly/core';
import { Environment, Plugin } from './model';
import { paramLabel } from './words';

/**
 * The form of a fault, built from what the plugin says about its parameters: a
 * new plugin on the server appears here without a change to this app. A default
 * is only shown, not filled in, so opening an experiment never changes it.
 */
export function faultFields(plugin: Plugin, env: Environment | undefined, readonly: boolean): FormlyFieldConfig[] {
  return plugin.info.params.map((p): FormlyFieldConfig => {
    const props: FormlyFieldConfig['props'] = {
      label: paramLabel(p),
      description: p.description + (p.default ? `. Default: ${p.default}` : ''),
      required: p.required,
      disabled: readonly,
    };
    let options = p.options;
    if (env && p.type === 'service') options = env.services.map((s) => s.name);
    if (env && p.name === 'proxy' && plugin.info.targetKind === 'toxiproxy') options = env.proxies;
    if (options) {
      const list = options.map((o) => ({ value: o as string | undefined, label: o }));
      if (!p.required) list.unshift({ value: undefined, label: `Default${p.default ? ` (${p.default})` : ''}` });
      return { key: p.name, type: 'native-select', props: { ...props, options: list } };
    }
    if (p.type === 'bool') {
      return { key: p.name, type: 'checkbox', props };
    }
    if (p.type === 'int' || p.type === 'float') {
      return {
        key: p.name,
        type: 'input',
        props: { ...props, type: 'number', min: p.min, max: p.max, step: p.type === 'int' ? 1 : ('any' as unknown as number) },
      };
    }
    return { key: p.name, type: 'input', props };
  });
}
