export interface ServerSentEvent {
  data: string;
  type: string;
  lastEventId: string;
  retryMs: number | undefined;
}

/**
 * 将已解码的 SSE 文本组装成事件。事件类型逐帧重置，ID 和重连间隔跨帧保留。
 * 调用方决定是否重连；对话 POST 重放会启动另一次模型生成。
 */
export function createSSEParser(onEvent: (event: ServerSentEvent) => void) {
  let pendingLine = "";
  let skipLeadingLF = false;
  let hasPendingFrame = false;
  let eventType = "";
  let lastEventId = "";
  let retryMs: number | undefined;
  const data: string[] = [];

  const readLine = (line: string) => {
    if (line === "") {
      if (data.length > 0) {
        onEvent({ data: data.join("\n"), type: eventType || "message", lastEventId, retryMs });
      }
      data.length = 0;
      eventType = "";
      hasPendingFrame = false;
      return;
    }
    if (line.startsWith(":")) return;
    hasPendingFrame ||= Boolean(line.trim());

    const separator = line.indexOf(":");
    const field = separator < 0 ? line : line.slice(0, separator);
    const afterColon = separator < 0 ? "" : line.slice(separator + 1);
    const value = afterColon.startsWith(" ") ? afterColon.slice(1) : afterColon;
    switch (field) {
      case "data":
        data.push(value);
        break;
      case "event":
        eventType = value;
        break;
      case "id":
        if (!value.includes("\0")) lastEventId = value;
        break;
      case "retry": {
        if (!/^[0-9]+$/.test(value)) break;
        const delay = Number(value);
        if (Number.isSafeInteger(delay)) retryMs = delay;
        break;
      }
    }
  };

  return {
    append(chunk: string) {
      if (!chunk) return;
      // CR、LF 和 CRLF 都是行尾。前一块以 CR 结束时，后续块首个 LF 属于同一个行尾。
      const text = skipLeadingLF && chunk.startsWith("\n") ? chunk.slice(1) : chunk;
      skipLeadingLF = chunk.endsWith("\r");
      const lines = (pendingLine + text.replace(/\r\n|\r/g, "\n")).split("\n");
      pendingLine = lines.pop() ?? "";
      for (const line of lines) readLine(line);
    },
    hasIncompleteFrame() {
      // 截断可能落在字段名中；纯注释尾部可以丢弃，应用事件必须有结束空行。
      return hasPendingFrame || (Boolean(pendingLine.trim()) && !pendingLine.startsWith(":"));
    },
  };
}
