# Go module dependency graph

A web-based Go module dependency visualizer that helps you explore and understand the dependency tree of any Go module.

🌐 **Try it live:** [go-mod-graph.samber.dev](https://go-mod-graph.samber.dev)

<a href="https://go-mod-graph.samber.dev" title="go-mod-graph.samber.dev">
  <img width="1330" height="887" alt="image" src="https://github.com/user-attachments/assets/2acf18d5-4001-42bb-9d0a-a479f32326df" />
</a>

## 🚀 Features

- ⚡ **Interactive Dependency Graph** - Interactive, zoomable dependency visualization
- 🔍 **Minimal Version Selection (MVS)** - Go's MVS algorithm for accurate dependency resolution
- 📦 **Version Management** - View and select module versions with searchable dropdown
- 📊 **Module Weights** - Optional size display with color-coded badges
- 🔧 **Custom Proxy Support** - Configure custom Go module proxy for enterprise/offline use
- 📚 **One-Click Documentation** - Click nodes to open module docs on pkg.go.dev

## ⛽️ Usage

### Development

Start the Go server and the frontend dev server:

```bash
# Terminal 1: Go server (http://localhost:8080)
cd server
TRUSTED_ORIGINS=http://localhost:5173 go run .

# Terminal 2: frontend dev server, pointed at the Go server
cd app
VITE_GO_MOD_PROXY_URL=http://localhost:8080 npm run dev
```

Open your browser and navigate to `http://localhost:5173`

### Production Build

```bash
export PORT=8080
export TRUSTED_ORIGINS=https://go-mod-graph.samber.dev
export METRICS_USER=xxxx
export METRICS_PASSWORD=yyyy

# Build the frontend, embed it, build the Go server
make build

./server/bin/server
```

The SPA (`app/dist`) is embedded in the binary: the server serves the app at `/`, the GOPROXY relay at `/proxy`, `/health` and `/metrics`.
`VITE_GO_MOD_PROXY_URL` is only needed when the SPA is hosted apart from the server.

## 🔄 Weekly data pipeline

A GitHub Actions workflow (`.github/workflows/weekly-crawl.yml`) runs every Monday at 03:00 UTC and on demand:

1. The crawler publishes new module data to S3-compatible object storage.
2. The server reloads its global files (`POST /internal/reload`).
3. Changed pages are purged from the CDN cache by URL, then warmed.

Run it manually from the Actions tab. Tick `dry_run` to crawl to a local directory without touching storage or the CDN; the purge and warm lists are attached to the run.

## 🤝 Contributing

- Ping me on Twitter [@samuelberthe](https://twitter.com/samuelberthe) (DMs, mentions, whatever :))
- Fork the [project](https://github.com/samber/go-mod-graph)
- Fix [open issues](https://github.com/samber/go-mod-graph/issues) or request new features

Don't hesitate ;)

## 👤 Contributors

![Contributors](https://contrib.rocks/image?repo=samber/go-mod-graph)

## 💫 Show your support

Give a ⭐️ if this project helped you!

[![GitHub Sponsors](https://img.shields.io/github/sponsors/samber?style=for-the-badge)](https://github.com/sponsors/samber)

## 📝 License

Copyright © 2026 [Samuel Berthe](https://github.com/samber).

This project is [MIT](./LICENSE) licensed.
