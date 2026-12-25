function unwrapCommand(command: string): string {
  const wrapper = /^(?:(?:\/[^\s]+\/)?(?:bash|sh|zsh))\s+-(?:lc|cl|c)\s+(['"])([\s\S]+)\1$/;
  const setup = /^(?:cd\s+(?:--\s+)?(?:'[^']+'|"[^"]+"|[^\s;&|]+)|(?:source|\.)\s+(?:'[^']*\.venv\/bin\/activate'|"[^"]*\.venv\/bin\/activate"|[^\s;&|]*\.venv\/bin\/activate))\s*&&\s*/;
  let text = command.trim();
  text = wrapper.exec(text)?.[2] ?? text;
  while (setup.test(text)) text = text.replace(setup, "");
  return text;
}

export function legacyTimeoutTitle(title: string | undefined): boolean {
  return title === "超时转到后台的命令" || title === "Command moved to the background after a timeout"; // i18n-ignore: legacy synthetic titles
}

export function backgroundCommandTitle(description: string | undefined, command: string, id: string): string {
  const name = description?.trim();
  if (name && !legacyTimeoutTitle(name) && name !== command.trim()) return name.replace(/\s+/g, " ").slice(0, 240);
  const line = unwrapCommand(command).split(/\r?\n/, 1)[0];
  const words = line.trim().split(/\s+/);
  return (/['";&|]/.test(line) || words.length > 5 ? words[0] : line.replace(/\s+/g, " ").slice(0, 80)) || id;
}
