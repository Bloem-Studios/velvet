// A scene description collapses past four lines or 400 characters.
export function isLongSceneDescription(text: string): boolean {
  return text.split('\n').length > 4 || text.length > 400;
}

export function getTruncatedSceneDescription(text: string): string {
  const lines = text.split('\n');
  if (lines.length > 4) return lines.slice(0, 4).join('\n');
  if (text.length > 400) return `${text.substring(0, 400)}...`;
  return text;
}
