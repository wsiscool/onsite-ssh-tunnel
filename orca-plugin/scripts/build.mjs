import * as esbuild from 'esbuild'
import { copyFile, mkdir } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')

await mkdir(resolve(root, 'dist'), { recursive: true })
await mkdir(resolve(root, 'panel'), { recursive: true })

await Promise.all([
  esbuild.build({
    entryPoints: [resolve(root, 'src/worker/index.ts')],
    outfile: resolve(root, 'dist/worker.mjs'),
    bundle: true,
    platform: 'node',
    target: 'node22',
    format: 'esm',
    minify: true,
    sourcemap: false,
    banner: {
      js: [
        `import { fileURLToPath as __tunnelFileURLToPath } from 'node:url';`,
        `import { dirname as __tunnelDirname } from 'node:path';`,
        `const __filename = __tunnelFileURLToPath(import.meta.url);`,
        `const __dirname = __tunnelDirname(__filename);`
      ].join('\n')
    }
  }),
  esbuild.build({
    entryPoints: [resolve(root, 'src/panel/main.tsx')],
    outfile: resolve(root, 'panel/app.js'),
    bundle: true,
    platform: 'browser',
    target: 'es2022',
    format: 'esm',
    jsx: 'automatic',
    jsxImportSource: 'preact',
    minify: true,
    sourcemap: false
  }),
  copyFile(resolve(root, 'src/panel/index.html'), resolve(root, 'panel/index.html')),
  copyFile(resolve(root, 'src/panel/styles.css'), resolve(root, 'panel/styles.css'))
])

console.log('[onsite-ssh-tunnel] built dist/worker.mjs and panel/app.js')
