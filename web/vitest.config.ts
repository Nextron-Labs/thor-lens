import { defineConfig, mergeConfig } from 'vitest/config'
import viteConfig from './vite.config.ts'

// Vitest reads this file instead of vite.config.ts, so `vite build` never
// loads the test settings. Merging keeps the plugins and module resolution of
// the application build.
export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      include: ['src/**/*.test.{ts,tsx}'],
      // Pure helpers run in Node. A test that needs the DOM opts in with a
      // `// @vitest-environment jsdom` comment at the top of its file.
      environment: 'node',
    },
  }),
)
