import { defineConfig } from 'vite';
export default defineConfig({
    build: { outDir: 'dist', emptyOutDir: true },
    resolve: { alias: { '@': '/js' } },
    server: {
        port: 3000,
        proxy: {
            '/api': 'http://localhost:3001',
            '/health': 'http://localhost:3001',
        },
    },
});
