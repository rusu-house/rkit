package shell

import "testing"

func TestReadPushIgnoresWrittenText(t *testing.T) {
	const push = "git push --force origin main"
	absent := []string{
		"cat > msg.txt <<'E'\n" + push + "\nE\ngit commit -F msg.txt",
		"S=/tmp/x; cat > \"$S/note.md\" <<'E'\n" + push + "\nE",
		"cat >> note.md <<\"E\"\n" + push + "\nE\ngo test ./...",
		"cat <<'E' > guard_test.go\n" + push + "\nE\ngo test ./...",
		"cat > a.md <<-'E'\n\t" + push + "\n\tE\npython3 lint.py",
		"cat > a.md <<'E'\n" + push + "\nE\ngit add a.md && git commit -q -F a.md; gh pr create --body-file a.md",
		"cat > a.md <<'E'\n" + push + "\nE\ncat > b.md <<'E'\n" + push + "\nE",
	}
	for _, command := range absent {
		if p, ok := ReadPush(command); p != nil || !ok {
			t.Errorf("%q: %v %v", command, p, ok)
		}
	}
	unreadable := []string{
		"cat > msg.txt <<'E'\ntext\nE\n" + push,
		"cat > msg.txt <<'E'\ntext\nE\ngit commit -F msg.txt && " + push,
		"cat > msg.txt <<E\n$(" + push + ")\nE",
		"cat > run.sh <<'E'\n" + push + "\nE\nbash run.sh",
		"cat > run.sh <<'E'\n" + push + "\nE\nbash \\\n run.sh",
		"cat > \"$S/run.sh\" <<'E'\n" + push + "\nE\n/bin/zsh \"$S/run.sh\"",
		"cat > run.sh <<'E'\n" + push + "\nE\n. ./run.sh",
		"cat > run.sh <<'E'\n" + push + "\nE\nchmod +x run.sh; ./run.sh",
		"cat > run.sh <<'E'\n" + push + "\nE\n./run.sh",
		"cat > ' ' <<'E'\n" + push + "\nE\n  \necho done",
		"cat > $F <<'E'\n" + push + "\nE\nsh ${F}",
		"cat > run.sh <<'E' | sh\n" + push + "\nE",
		"cat > run.sh <<'E'\n" + push + "\n E",
		"cat <<'E' | sh\n" + push + "\nE",
		"bash <<'E'\n" + push + "\nE",
		"python3 - <<'E'\nimport subprocess\nsubprocess.run([\"git\", \"push\"])\nE",
	}
	for _, use := range []string{
		"DEBUG=1 ./run.sh", "timeout 60 ./run.sh", "if ./run.sh; then echo ok; fi", "( ./run.sh )",
		"uv run run.sh", "cat run.sh | bash", "bash<run.sh", "git add run.sh && ./run.sh", "git add $(./run.sh)",
		"F=run.sh; sh $F", "ls run.sh | xargs sh",
	} {
		unreadable = append(unreadable, "cat > run.sh <<'E'\n"+push+"\nE\n"+use)
	}
	for _, command := range unreadable {
		if p, ok := ReadPush(command); p != nil || ok {
			t.Errorf("%q: %v %v", command, p, ok)
		}
	}
}
