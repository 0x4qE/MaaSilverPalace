import type { FullConfig } from '@nekosu/maa-tools'
import { dirname } from 'node:path'
import { fileURLToPath } from 'node:url'

const cwd = dirname(fileURLToPath(import.meta.url))

const config: FullConfig = {
  cwd,
  maaVersion: 'latest',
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
      'install/agent/maasp': 'launch-maasp-go-agent',
    },
  },
}

export default config
