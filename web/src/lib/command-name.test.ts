import { describe, expect, it } from "vitest";
import { commandName } from "./command-name";

const names = (cases: [line: string, name: string][]) => cases.forEach(([line, name]) => expect([line, commandName(line)]).toEqual([line, name]));

describe("commandName", () => {
  it("is the program and the plain words after it, up to the first option or file; after that only files, by their name", () => {
    names([
      ["npm test", "npm test"],
      ["npm run lint -- --fix part", "npm run lint"],
      ["git log --oneline -5 | head", "git log"],
      ["go test -race -count=1 ./internal/assistant -run TestA", "go test"],
      ["npx vitest run src/lib --reporter=dot src/lib/a.test.ts", "npx vitest run src/lib a.test.ts"],
      ["sed -n 1,60p web/src/lib/work-groups.ts", "sed work-groups.ts"],
      ["git commit -m 'fix: a; b && c'", "git commit"],
      ["cat 文档/变更记录.md", "cat 变更记录.md"],
      ["git mv a.ts lib/b.ts", "git mv a.ts b.ts"],
      ["node scripts/check-size.mjs dist", "node check-size.mjs"],
      ["python3 - <<'EOF'\nimport os; os.getcwd()\nEOF", "python3"],
    ]);
  });

  it("leaves out what only sets the stage: folders, variables, wrappers, waiting, the ends of pipes", () => {
    names([
      ["cd /home/someone/work/app && npm test 2>&1 | tail -20", "npm test"],
      ["NODE_ENV=test CI=1 npm test", "npm test"],
      ["export A=1; set -e\n# the tests\nnpm test", "npm test"],
      ["(time timeout 120 npm test) > /tmp/out.log 2>&1; echo \"exit $?\"", "npm test"],
      ["bash -lc 'cd /w && npm test'", "npm test"],
      ["/usr/local/bin/node /tmp/tools/check.mjs", "node check.mjs"],
      ["$(npm bin)/eslint src", "eslint src"],
      ["git -C /home/someone/work/app status --short", "git status"],
      ["until curl -s localhost:3000; do sleep 1; done", "curl"],
      ["for f in a b; do npx tsc -p $f; done", "npx tsc"],
      ["env -u http_proxy --unset https_proxy CI=1 git fetch origin main", "git fetch origin main"],
      ["sudo -n systemctl restart web; sudo -u app make build", "systemctl restart web · make build"],
      ["command -v node && node --version", "node"],
      ["cat > a.mjs <<'EOF'\nconst a = 1;\nEOF\nnode a.mjs", "cat · node a.mjs"],
      ["FILES=(a.go b.go); FILES+=(c.go)\ngofmt -l \"${FILES[@]}\"", "gofmt"],
      ["TARGETS=(darwin-arm64\n  linux-amd64\n)\ngo build ./...", "go build ./..."],
      ["for ((i = 0; i < 3; i += 1)); do npm test; done", "npm test"],
      ["check() { node check.mjs \"$@\"; }\ncheck a.txt; check b.txt", "node check.mjs"],
      ["cd /w; sleep 5", ""],
      ["", ""],
    ]);
  });

  it("names several commands in one call in their order, each once", () => {
    names([
      ["npx tsc -b && npx vitest run src/lib; npm run build", "npx tsc · npx vitest run src/lib · npm run build"],
      ["git status\ngit status --short\ngit diff", "git status · git diff"],
      ["diff <(git show HEAD:a.json) a.json", "diff a.json"],
      ["echo '{}' | node check.mjs | head", "node check.mjs"],
    ]);
  });

  it("never lets a value in: no header, address, variable, option or quoted text, and nothing after a word about credentials", () => {
    const SECRETS = ["hunter2", "s3cr3t-value", "ghp_" + "16C7e42F292c6912E7710c838347Ae178B4a", "eyJhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxIn0.c2lnbmF0dXJl"];
    for (const secret of SECRETS) {
      const lines: [string, string][] = [
        [`curl -s -H "Authorization: Bearer ${secret}" https://api.example.com/v1/me`, "curl"],
        [`curl -s https://owner:${secret}@example.com/a.json?token=${secret}`, "curl"],
        [`git clone https://owner:${secret}@example.com/app.git`, "git clone"],
        [`API_KEY=${secret} npm test`, "npm test"],
        [`env API_KEY=${secret} npm test API_KEY=${secret}`, "npm test"],
        [`export API_KEY=${secret} && npm test`, "npm test"],
        [`bash -c 'API_KEY=${secret} npm test'`, "npm test"],
        [`npm publish --otp ${secret}`, "npm publish"],
        [`mysql -u root -p${secret} app`, "mysql"],
        [`sshpass -p ${secret} ssh host`, "sshpass"],
        [`curl -u owner:${secret} example.com`, "curl"],
        [`tool run -p ${secret}.pass other`, "tool run"],
        [`tool run --password ${secret} notes.md`, "tool run"],
        [`python3 tools/run.py ${secret} notes.md`, "python3 run.py notes.md"],
        [`./deploy.sh ${secret}`, "deploy.sh"],
        [`docker login -u owner -p ${secret}`, "docker login"],
        [`echo ${secret} | docker login -u owner --password-stdin`, "docker login"],
        [`gh auth login --with-token <<< "${secret}"`, "gh auth"],
        [`aws configure set aws_secret_access_key ${secret}`, "aws configure set aws_secret_access_key"],
        [`vault login ${secret}`, "vault login"],
        [`psql postgres://owner:${secret}@db/app`, "psql"],
        [`node -e "login('${secret}')"`, "node"],
      ];
      names(lines);
      for (const [line] of lines) expect(commandName(line)).not.toContain(secret);
    }
  });

  it("has no name for a line with a command it cannot read: never a guess, and never half of it", () => {
    names([
      ['"$BIN" check', ""],
      ["$TOOL run && npm test", ""],
      ["0123abcd00004000 && npm test", ""],
      ['bash -c "$SCRIPT"', ""],
      ["command -v node", ""],
      ["((attempt++)); npm test", ""],
      ["while ((n < 3)); do npm test; done", ""],
      ["case $1 in start) npm test;; esac", ""],
      ["function check { npm test; }; check", ""],
      ["SECONDS", ""],
    ]);
  });

  it("shows no address: no host, no number of one, no account at one", () => {
    names([
      ["ssh owner@192.0.2.7 uptime", "ssh"],
      ["ping 198.51.100.3", "ping"],
      ["git config user.email owner@example.com", "git config user.email"],
      ["curl api.internal.example.com:8080/health", "curl"],
      ["go get example.org/tools/check", "go get"],
      ["npx vitest run src/a.progressive.test.tsx docker-compose.prod.yml", "npx vitest run a.progressive.test.tsx docker-compose.prod.yml"],
    ]);
  });

  it("shows no hash and no id, and a file in a folder named by one still by its name", () => {
    names([
      ["git show 049339cd54 --stat", "git show"],
      ["tool get todo_b634b751e9343abc", "tool get"],
      ["tool open 0123abcd-0000-4000-8000-000000000000", "tool open"],
      ["cat /tmp/0123abcd00004000800000000000/notes.md", "cat notes.md"],
      ["cat /tmp/tasks/bxy12z345.output", "cat"],
      ["sha256sum app.tar.gz", "sha256sum app.tar.gz"],
      ["kill 1234", "kill 1234"],
    ]);
  });

  it("says with a … that a very long call goes on, and never shows half a word", () => {
    const long = `npm test && npx vitest run ${"src/views/chat/".repeat(80)}a.test.ts && npm run build`;
    expect(commandName(long)).toBe("npm test · npx vitest run …");
    expect(commandName(long.slice(0, 1000))).toBe(commandName(long)); // as a folded range has it
    expect(commandName(`python3 - <<'EOF'\n${"x = 1\n".repeat(400)}EOF\nnpm test`)).toBe("python3 …");
  });

  it("reads broken and endless lines in no time", () => {
    for (const line of ["'".repeat(50_000), "$(".repeat(50_000), "A=(b ".repeat(50_000), "((a ".repeat(50_000), "a ".repeat(50_000), "<<E\n".repeat(20_000), `npm test "${"\\".repeat(50_000)}`]) {
      const from = performance.now();
      commandName(line);
      expect(performance.now() - from).toBeLessThan(50);
    }
  });
});
