import { defineConfig, devices } from '@playwright/test';
export default defineConfig({
    testDir: './tests/e2e',
    fullyParallel: false,
    workers: 1,
    use: {
        baseURL: process.env.E2E_BASE_URL || 'http://localhost:4173',
        ...devices['iPhone 13'],
        defaultBrowserType: process.env.E2E_BROWSER === 'webkit' ? 'webkit' : 'chromium',
        trace: 'retain-on-failure',
    },
    webServer: process.env.E2E_BASE_URL
        ? undefined
        : {
              command: 'go run ./cmd/buscatcher',
              url: 'http://localhost:4173/health',
              env: {
                  PORT: '4173',
                  PUBLIC_ORIGIN: 'http://localhost:4173',
                  DATA_DIR: '/tmp/buscatcher-e2e-state',
              },
              reuseExistingServer: false,
          },
});
