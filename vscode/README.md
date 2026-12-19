# Hark MCP for VS Code

Lets [Hark](https://hark.com) reach this computer over MCP, and shows everything Hark does as a saved chat in VS Code.

- **Hark chat** in the activity bar: Hark's messages, your replies, and every command Hark runs, saved locally.
- **Live commands**: each one shows up as it starts and updates with its output and exit code. They run headless (turn on `harkmcp.showTerminal` to also watch them in a terminal).
- **Starts itself**: the bundled `harkmcp` server and a Cloudflare tunnel come up with VS Code.

**Connect Hark:** run **Hark: Copy Connection Details**, paste the message to Hark, then paste the token into the secure form Hark shows you.

Setup, tools, security and settings: https://github.com/BolinoIR/harkmcp
