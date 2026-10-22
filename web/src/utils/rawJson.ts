function syntaxHighlight(json: string): string {
  json = json.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  // The string alternative is unrolled. A per-character loop such as "(\\.|[^\\"])*" pushes one
  // backtrack frame per character, and V8 throws RangeError once one string is about 4 million
  // characters long; this form pushes one frame per escape sequence instead.
  return json.replace(
    /("[^"\\]*(?:\\.[^"\\]*)*"(\s*:)?|\b(true|false|null)\b|-?\d+(?:\.\d*)?(?:[eE][+-]?\d+)?)/g,
    (match) => {
      let cls = 'json-number';
      if (/^"/.test(match)) {
        cls = /:$/.test(match) ? 'json-key' : 'json-string';
      } else if (/true|false/.test(match)) {
        cls = 'json-boolean';
      } else if (/null/.test(match)) {
        cls = 'json-null';
      }
      return `<span class="${cls}">${match}</span>`;
    }
  );
}

export function prettifyJSON(jsonStr: string | undefined): string {
  if (!jsonStr) return '';
  try {
    return JSON.stringify(JSON.parse(jsonStr), null, 2);
  } catch {
    return jsonStr;
  }
}

export function formatJSON(jsonStr: string | undefined): string {
  if (!jsonStr) return '<span class="json-null">null</span>';
  return syntaxHighlight(prettifyJSON(jsonStr));
}
