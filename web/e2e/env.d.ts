// The browser test runs in Node.js, whose type definitions the web build does
// not install. These are the parts of it that the test uses.
declare const process: { env: Record<string, string | undefined> };
