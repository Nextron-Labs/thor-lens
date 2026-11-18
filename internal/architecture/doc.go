// Package architecture holds no code that runs. Its test keeps the layers of
// THOR Lens apart, by the imports of every package below internal/:
//
//   - core: the evidence pipeline and what serves it to a client, which are
//     the importer, the network receiver (ingest), storage, the MCP tools and
//     the types they share. The workstation and the service profile, the web
//     interface and any other front end are built on it, so it imports
//     nothing but itself.
//   - agents: the AI workers and the standalone thorlens-agents command. They
//     reach a case through MCP and may import core, never the server.
//   - server: the HTTP API, the embedded web interface and the case
//     lifecycle. It may import core and agents.
//   - cli: the thorlens command line, which may import everything.
//
// A new package below internal/ must be given a layer in the test.
package architecture
