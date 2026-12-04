package lspinstall

type installKind int

const (
	kindArchive installKind = iota
	kindNPM
	kindGo
)

type packageSpec struct {
	version        string
	kind           installKind
	assets         map[string]asset
	packages       []string
	entry, minNode string
	args           []string // Arguments after the npm entry point.
}

type asset struct {
	url, sha256, format, executable string
	size                            int64
}

const (
	rustAnalyzerVersion = "2026-11-30"
	clangdVersion       = "23.1.0"
	nodeVersion         = "v26.14.0"
	pyrightVersion      = "1.1.414"
	tsServerVersion     = "6.1.0"
	typescriptVersion   = "6.0.3"
	vscodeLSPVersion    = "4.10.0"
	yamlLSPVersion      = "2.0.0"
	vueLSPVersion       = "3.3.14"
	astroLSPVersion     = "2.17.3"
	bashLSPVersion      = "5.8.1"
	dockerLSPVersion    = "0.15.0"
	intelephenseVersion = "1.18.5"
	svelteLSPVersion    = "0.18.8"
	claudeACPVersion    = "0.114.0"
	codexACPVersion     = "2.13.0"
)

// Archive digests come from the GitHub release asset metadata or Node's
// SHASUMS256.txt. npm versions, scripts, and engines come from the npm registry.
var manifest = map[string]packageSpec{
	"rust-analyzer": {
		version: rustAnalyzerVersion,
		kind:    kindArchive,
		assets: map[string]asset{
			"darwin/arm64":    rustAnalyzerAsset("aarch64-apple-darwin", "gz", "rust-analyzer", "117f70bf115bb3a280606e1b38d72ebf3782c8ba47d1ed1c71c58d302c2f047a", 14382831),
			"darwin/amd64":    rustAnalyzerAsset("x86_64-apple-darwin", "gz", "rust-analyzer", "99e52ed45f12012fd008b3060c03613aecf27088fcf7f7cad40fcd6a6b675e41", 15061747),
			"linux/amd64/gnu": rustAnalyzerAsset("x86_64-unknown-linux-gnu", "gz", "rust-analyzer", "15adb90cfe2abc96b96806de31f644e3230cc47e632c3da9af1912d0f53f1ba7", 15754079),
			"linux/amd64/musl": rustAnalyzerAsset("x86_64-unknown-linux-musl", "gz", "rust-analyzer",
				"d251baae7b884360a6c0b40c9c1b15292936686c06183624a26b1742c9bd7f2a", 15857756),
			"linux/arm64/gnu": rustAnalyzerAsset("aarch64-unknown-linux-gnu", "gz", "rust-analyzer", "963b8bbe50952e433ac93d9158050605b6453953aa8ad729d1b6d2930f644fc7", 15192179),
			"windows/amd64":   rustAnalyzerAsset("x86_64-pc-windows-msvc", "zip", "rust-analyzer.exe", "54c1103bd2e9fa94a9814aebd053f0dd9a80a3b260830e5333ce448cbfc18a61", 18174482),
			"windows/arm64":   rustAnalyzerAsset("aarch64-pc-windows-msvc", "zip", "rust-analyzer.exe", "07abc1db32bb3886c4c46a25f2cdb7a126ea13c7cb6c13b37bc8ea53f698c67b", 16264612),
		},
	},
	"clangd": {
		version: clangdVersion,
		kind:    kindArchive,
		assets: map[string]asset{
			"darwin/arm64":    clangdMacAsset,
			"darwin/amd64":    clangdMacAsset,
			"linux/amd64/gnu": clangdAsset("linux", "clangd", "e53b1a96196095faedb7642cf64964f7fb9ad4a0c1f00dd2c172a3d9dcbafdfd", 117949007),
			"windows/amd64":   clangdAsset("windows", "clangd.exe", "23412a240756a162e7b98a282f36aa2a23a88db5ce16a0cbc4fef7253768c810", 29690805),
		},
	},
	"pyright": {
		version:  pyrightVersion,
		kind:     kindNPM,
		packages: []string{"pyright@" + pyrightVersion},
		entry:    "node_modules/pyright/langserver.index.js",
		minNode:  "14.0.0",
		args:     []string{"--stdio"},
	},
	"typescript-language-server": {
		version:  tsServerVersion,
		kind:     kindNPM,
		packages: []string{"typescript-language-server@" + tsServerVersion, "typescript@" + typescriptVersion},
		entry:    "node_modules/typescript-language-server/lib/cli.mjs",
		minNode:  "22.22.2",
		args:     []string{"--stdio"},
	},
	"vscode-json-language-server": {
		version:  vscodeLSPVersion,
		kind:     kindNPM,
		packages: []string{"vscode-langservers-extracted@" + vscodeLSPVersion},
		entry:    "node_modules/vscode-langservers-extracted/bin/vscode-json-language-server",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"vscode-css-language-server": {
		version:  vscodeLSPVersion,
		kind:     kindNPM,
		packages: []string{"vscode-langservers-extracted@" + vscodeLSPVersion},
		entry:    "node_modules/vscode-langservers-extracted/bin/vscode-css-language-server",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"vscode-html-language-server": {
		version:  vscodeLSPVersion,
		kind:     kindNPM,
		packages: []string{"vscode-langservers-extracted@" + vscodeLSPVersion},
		entry:    "node_modules/vscode-langservers-extracted/bin/vscode-html-language-server",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"yaml-language-server": {
		version:  yamlLSPVersion,
		kind:     kindNPM,
		packages: []string{"yaml-language-server@" + yamlLSPVersion},
		entry:    "node_modules/yaml-language-server/bin/yaml-language-server",
		minNode:  "22.13.0",
		args:     []string{"--stdio"},
	},
	"vue-language-server": {
		version:  vueLSPVersion,
		kind:     kindNPM,
		packages: []string{"@vue/language-server@" + vueLSPVersion, "typescript@" + typescriptVersion},
		entry:    "node_modules/@vue/language-server/bin/vue-language-server.js",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"astro-language-server": {
		version:  astroLSPVersion,
		kind:     kindNPM,
		packages: []string{"@astrojs/language-server@" + astroLSPVersion},
		entry:    "node_modules/@astrojs/language-server/bin/nodeServer.js",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"bash-language-server": {
		version:  bashLSPVersion,
		kind:     kindNPM,
		packages: []string{"bash-language-server@" + bashLSPVersion},
		entry:    "node_modules/bash-language-server/out/cli.js",
		minNode:  "20.0.0",
		args:     []string{"start"},
	},
	"docker-langserver": {
		version:  dockerLSPVersion,
		kind:     kindNPM,
		packages: []string{"dockerfile-language-server-nodejs@" + dockerLSPVersion},
		entry:    "node_modules/dockerfile-language-server-nodejs/bin/docker-langserver",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"intelephense": {
		version:  intelephenseVersion,
		kind:     kindNPM,
		packages: []string{"intelephense@" + intelephenseVersion},
		entry:    "node_modules/intelephense/lib/intelephense.js",
		minNode:  "20.0.0",
		args:     []string{"--stdio"},
	},
	"svelte-language-server": {
		version:  svelteLSPVersion,
		kind:     kindNPM,
		packages: []string{"svelte-language-server@" + svelteLSPVersion, "typescript@" + typescriptVersion},
		entry:    "node_modules/svelte-language-server/bin/server.js",
		minNode:  "18.0.0",
		args:     []string{"--stdio"},
	},
	"gopls": {
		version: "v0.24.0",
		kind:    kindGo,
	},
	"claude-agent-acp": {
		version: claudeACPVersion,
		kind:    kindArchive,
		assets: map[string]asset{
			// The ACP registry lists the Darwin and Linux digests. The GitHub
			// release also provides Windows assets and declares all asset sizes.
			"darwin/arm64":     claudeACPAsset("darwin-arm64", "zip", "claude-agent-acp", "d4067e15c865a7a1fdd0025bfd1623201378b7eae678402e2393c5a6a11aa508", 218393770),
			"darwin/amd64":     claudeACPAsset("darwin-x64", "zip", "claude-agent-acp", "8c31a27c7f9a1784b557dbee3bccdd5c38727c58e94cebe95bda0b5b195c61b9", 229445376),
			"linux/arm64/gnu":  claudeACPAsset("linux-arm64", "tar.gz", "claude-agent-acp", "bca4bd38c506ee625bb9b596c97cd943618ea242df36bd8d4a781b9c610379a0", 237010408),
			"linux/amd64/gnu":  claudeACPAsset("linux-x64", "tar.gz", "claude-agent-acp", "330fdfdccb85218f0d301589cb0743a40685578092b7fc67e21601bc6a017ad1", 240819985),
			"linux/arm64/musl": claudeACPAsset("linux-arm64-musl", "tar.gz", "claude-agent-acp", "301ee7421c0a87f5936549f4f8ca08326ba3739fdcb12339ff235a7efbd72ac5", 225962865),
			"linux/amd64/musl": claudeACPAsset("linux-x64-musl", "tar.gz", "claude-agent-acp", "05c2258785f93ae65b7b7f24a7a6ff3d93ac8049c1cc62f3021c2ad06614f045", 229251073),
			"windows/arm64":    claudeACPAsset("windows-arm64", "zip", "claude-agent-acp.exe", "936546505cc67d15a15374af328a230a43ae211f6ed7a461fb5d6d41eb8ee516", 241545840),
			"windows/amd64":    claudeACPAsset("windows-x64", "zip", "claude-agent-acp.exe", "153aeaa2e63288eb9241fe76c99723f25e9d50559a852bc1f589a3c0396bc1b4", 250243356),
		},
	},
	"codex-acp": {
		version:  codexACPVersion,
		kind:     kindNPM,
		packages: []string{"@agentclientprotocol/codex-acp@" + codexACPVersion},
		entry:    "node_modules/@agentclientprotocol/codex-acp/dist/index.js",
		// The package omits engines.node. Use the Node 24 line tested by
		// upstream, which supports Zstandard decompression for session replay.
		minNode: "24.0.0",
	},
	"node": {
		version: nodeVersion,
		kind:    kindArchive,
		assets: map[string]asset{
			"darwin/arm64":     nodeAsset("darwin-arm64", "tar.gz", "bin/node", "1c65aaa7d4f1a86e3448f09c536ea45f6e23e2ef472390eee080e9a8deb9a1fe", 58318372),
			"darwin/amd64":     nodeAsset("darwin-x64", "tar.gz", "bin/node", "beb83702da2b17cef03a9b714ece776ccdc4cc424c21d6403e4f5d12d9a74ce8", 59814130),
			"linux/amd64/gnu":  nodeAsset("linux-x64", "tar.gz", "bin/node", "a7fa9204c3f21869de0e3e6658ad8fbd119ade99de373d5791c3b72a7f34341c", 63855950),
			"linux/amd64/musl": nodeAsset("linux-x64-musl", "tar.gz", "bin/node", "aa2362a7060d38d68e42eec92b6044117a447b1435053d0d7a732584520fc75f", 62538603),
			"linux/arm64/gnu":  nodeAsset("linux-arm64", "tar.gz", "bin/node", "206121672327663b8b41d73a3a72bd412f4e5d336aad55cbdb3abe4af06787c7", 63136600),
			"windows/amd64":    nodeAsset("win-x64", "zip", "node.exe", "3a86e25cddbf8d669289f91130c59ba6b0d4a0f4726a5a1d85f26ea50806920c", 41097160),
			"windows/arm64":    nodeAsset("win-arm64", "zip", "node.exe", "0ac064b041fe012ca8f95ee97f021f1d9538bb01b891d069a26a1874d1a17c20", 36824372),
		},
	},
}

// The release workflow builds one universal Mach-O with x86_64 and arm64.
var clangdMacAsset = clangdAsset("mac", "clangd", "1082e6638223b785ca2daf0939f13afcd0bb95c84ee9a4bbaff4745365159253", 100060151)

func rustAnalyzerAsset(triple, format, executable, digest string, size int64) asset {
	const prefix = "https://github.com/rust-lang/rust-analyzer/releases/download/" + rustAnalyzerVersion + "/rust-analyzer-"
	return asset{prefix + triple + "." + format, digest, format, executable, size}
}

func clangdAsset(platform, executable, digest string, size int64) asset {
	const prefix = "https://github.com/clangd/clangd/releases/download/" + clangdVersion + "/clangd-"
	return asset{prefix + platform + "-" + clangdVersion + ".zip", digest, "zip", "clangd_" + clangdVersion + "/bin/" + executable, size}
}

func claudeACPAsset(platform, format, executable, digest string, size int64) asset {
	const prefix = "https://github.com/agentclientprotocol/claude-agent-acp/releases/download/v" + claudeACPVersion + "/claude-agent-acp-"
	return asset{prefix + platform + "." + format, digest, format, executable, size}
}

func nodeAsset(platform, format, executable, digest string, size int64) asset {
	const prefix = "https://nodejs.org/dist/" + nodeVersion + "/"
	base := "node-" + nodeVersion + "-" + platform
	return asset{prefix + base + "." + format, digest, format, base + "/" + executable, size}
}
