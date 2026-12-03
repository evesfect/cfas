import type { components } from "./api.gen";

type Schemas = components["schemas"];
export type Message = Schemas["Message"];
export type ServiceHealth = Schemas["ServiceHealth"];

export interface Handlers {
  onMessage: (m: Message) => void;
  onDisconnect?: () => void;
  retryMs?: number;
  WebSocketImpl?: typeof WebSocket;
}

export interface HubConnection {
  stop: () => void;
}

/** Connect opens the hub socket and keeps it open until stop is called. */
export type Connect = (url: string, handlers: Handlers) => HubConnection;

const defaultRetryMs = 2000;

export const connectHub: Connect = (url, { onMessage, onDisconnect, retryMs = defaultRetryMs, WebSocketImpl = WebSocket }) => {
  let stopped = false;
  let socket: WebSocket;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const open = () => {
    socket = new WebSocketImpl(url);
    socket.onmessage = (e) => onMessage(JSON.parse(e.data) as Message);
    socket.onclose = () => {
      if (stopped) return;
      onDisconnect?.();
      timer = setTimeout(open, retryMs);
    };
  };
  open();

  return {
    stop: () => {
      stopped = true;
      clearTimeout(timer);
      socket.close();
    },
  };
};
