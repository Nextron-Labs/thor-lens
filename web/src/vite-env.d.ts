/// <reference types="vite/client" />

// Set by vite.config.ts.
declare const __THORLENS_VERSION__: string;

declare module '*.css' {
  const content: string;
  export default content;
}

