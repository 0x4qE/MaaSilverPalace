import type { FullConfig } from '@nekosu/maa-tools'
import { dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const cwd = dirname(fileURLToPath(import.meta.url))

const config: FullConfig = {
  cwd,
  maaVersion: '6.0.0',
  maaStdoutLevel: 'Error',
  maaLogDir: 'tests/maatools',
  interfacePath: 'assets/interface.json',
  check: {
    override: {
      'mpe-config': 'error',
    },
  },
  vscode: {
    agents: {
      'agent/maasp': 'MaaSP Go Agent (MSE Debug)',
    },
  },
}

export default config
