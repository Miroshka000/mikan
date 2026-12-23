/** Where the string that begins at start ends: the index of its closing quote. */
function endOfString(text: string, start: number): number {
  for (let i = start + 1; ; i++) {
    if (text[i] === "\\") i++;
    else if (text[i] === '"' || i >= text.length) return i;
  }
}

/** The parts of the object or the list in text, which JSON.parse has taken before: each as it is written. */
export function rawElements(text: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let start = 0;
  const end = (at: number): void => {
    const part = text.slice(start, at).trim();
    if (part !== "") parts.push(part);
    start = at + 1;
  };
  for (let i = 0; i < text.length; i++) {
    switch (text[i]) {
      case '"':
        i = endOfString(text, i);
        break;
      case "[":
      case "{":
        if (depth++ === 0) start = i + 1;
        break;
      case "]":
      case "}":
        if (--depth === 0) end(i);
        break;
      case ",":
        if (depth === 1) end(i);
    }
  }
  return parts;
}

/** The fields of the object in text, which JSON.parse has taken before: the value of each as it is written. */
export function rawFields(text: string): Map<string, string> {
  return new Map(
    rawElements(text).map((part) => {
      const end = endOfString(part, 0) + 1;
      return [JSON.parse(part.slice(0, end)) as string, part.slice(part.indexOf(":", end) + 1).trim()];
    }),
  );
}
