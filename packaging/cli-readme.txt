harkmcp CLI  (version VERSION)
==============================
One program, nothing else to install. Works in any terminal: Windows Terminal,
PowerShell, cmd.exe, macOS Terminal, any Linux terminal. No VS Code needed.

  harkmcp chat         the Hark chat right in your terminal (starts the server if it isn't running)
  harkmcp              run the server in this window (Ctrl+C stops it)
  harkmcp connect      the URL and token to give Hark
  harkmcp status       is it running, the URL, tunnel state
  harkmcp ngrok TOKEN [DOMAIN]   use ngrok for the tunnel (works through VPNs)
  harkmcp stop         stop the background server
  harkmcp help         everything else

In the chat:  type and press Enter to reply · /file <path> attaches a file ·
/accounts and /use <n> switch Hark accounts · /handoff · /new · /quit

On macOS, if Gatekeeper blocks it the first time:  xattr -d com.apple.quarantine ./harkmcp
Mouse, keyboard and window tools only work on Windows.
https://github.com/BolinoIR/harkmcp
