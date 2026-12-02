import type { components } from "./api.gen";

type Schemas = components["schemas"];
export type Message = Schemas["Message"];
export type ClientMessage = Schemas["ClientMessage"];
export type OutputMessage = Schemas["OutputMessage"];
export type ServiceHealth = Schemas["ServiceHealth"];
export type Session = Schemas["Session"];

export interface Handlers {
  onMessage: (m: Message) => void;
  /** Called on every (re)connection, before any message. */
  onOpen?: () => void;
  onDisconnect?: () => void;
  retryMs?: number;
  WebSocketImpl?: typeof WebSocket;
}

export interface HubConnection {
  /** Sends a message; dropped while disconnected, so state is re-sent from onOpen. */
  send: (m: ClientMessage) => void;
  stop: () => void;
}

/** Connect opens the hub socket and keeps it open until stop is called. */
export type Connect = (url: string, handlers: Handlers) => HubConnection;

const defaultRetryMs = 2000;

export const connectHub: Connect = (url, { onMessage, onOpen, onDisconnect, retryMs = defaultRetryMs, WebSocketImpl = WebSocket }) => {
  let stopped = false;
  let socket: WebSocket;
  let timer: ReturnType<typeof setTimeout> | undefined;

  const open = () => {
    socket = new WebSocketImpl(url);
    socket.onopen = () => onOpen?.();
    socket.onmessage = (e) => onMessage(JSON.parse(e.data) as Message);
    socket.onclose = () => {
      if (stopped) return;
      onDisconnect?.();
      timer = setTimeout(open, retryMs);
    };
  };
  open();

  return {
    send: (m) => {
      if (socket.readyState === WebSocketImpl.OPEN) socket.send(JSON.stringify(m));
    },
    stop: () => {
      stopped = true;
      clearTimeout(timer);
      socket.close();
    },
  };
};
