# Selene Scripted Terminal Showcase (Charm VHS)
# Run with: vhs demo/selene.tape
# Override output path with: vhs demo/selene.tape -o /path/to/selene.mp4

Output "selene-showcase.mp4"

Require selene
Require go

Set Shell "bash"
Set Width 1280
Set Height 720
Set FontSize 16
Set LineHeight 1.15
Set Padding 20
Set Framerate 30
Set TypingSpeed 55ms
Set WindowBar Colorful
Set Theme "Catppuccin Mocha"

# Prepare an isolated synthetic Go package off-camera so frame 0 starts settled
# with zero personal paths or repository side effects.
Hide
Type@1ms "unset PROMPT_COMMAND; unalias -a 2>/dev/null; export PS1='$ '"
Enter
Type@1ms `DEMO_DIR=$(mktemp -d /tmp/selene-demo.XXXXXX) && trap 'rm -rf "$DEMO_DIR"' EXIT HUP INT TERM && cd "$DEMO_DIR"`
Enter
Type@1ms "go mod init example.com/pricing"
Enter
Type@1ms "cat <<'EOF' > pricing.go"
Enter
Type@1ms "package pricing"
Enter
Type@1ms ""
Enter
Type@1ms "// Total returns the order total with a $5 bulk discount at 10+ items."
Enter
Type@1ms "func Total(price, qty int) int {"
Enter
Type@1ms "    subtotal := price * qty"
Enter
Type@1ms "    if qty >= 10 {"
Enter
Type@1ms "        return subtotal - 5"
Enter
Type@1ms "    }"
Enter
Type@1ms "    return subtotal"
Enter
Type@1ms "}"
Enter
Type@1ms "EOF"
Enter
Type@1ms "cat <<'EOF' > pricing_test.go"
Enter
Type@1ms "package pricing"
Enter
Type@1ms ""
Enter
Type@1ms 'import "testing"'
Enter
Type@1ms ""
Enter
Type@1ms "func TestTotal(t *testing.T) {"
Enter
Type@1ms "    if got := Total(10, 5); got != 50 {"
Enter
Type@1ms '        t.Fatalf("Total(10, 5) = %d, want 50", got)'
Enter
Type@1ms "    }"
Enter
Type@1ms "    if got := Total(10, 12); got != 115 {"
Enter
Type@1ms '        t.Fatalf("Total(10, 12) = %d, want 115", got)'
Enter
Type@1ms "    }"
Enter
Type@1ms "}"
Enter
Type@1ms ""
Enter
Type@1ms "func TestSmoke(t *testing.T) {"
Enter
Type@1ms "    _ = Total(0, 1)"
Enter
Type@1ms "}"
Enter
Type@1ms "EOF"
Enter
Type@1ms "gofmt -w pricing.go && clear && echo '$ cat -n pricing.go' && cat -n pricing.go && echo '' && echo '$ go test -cover ./...' && go test -cover ./..."
Enter
Wait+Line@30s /^\$$/
Show

# Scene 0: Settled opening screen (100% statement coverage on pricing.go)
Sleep 4s

# Scene 1: Standard Selene run (caught vs. survived mutants + zero-kill test)
Ctrl+L
Type "selene ."
Enter
Wait+Line@30s /^\$$/
Sleep 5s

# Scene 2: Verbose mode (-v) pinpointing the surviving boundary mutant on line 6
Ctrl+L
Type "selene -v ."
Enter
Wait+Line@30s /^\$$/
Sleep 5s

# Scene 3: Machine-readable JSON output with parallel workers (-json -workers 4)
Ctrl+L
Type "selene -json -workers 4 ."
Enter
Wait+Line@30s /^\$$/
Sleep 4s
