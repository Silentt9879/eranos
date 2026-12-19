// FakeSocket stands in for the browser's WebSocket in tests, which open,
// send to and drop each one by hand.

type Handler<E> = ((event: E) => void) | null;

export class FakeSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  /** Every socket made since the last reset, oldest first. */
  static made: FakeSocket[] = [];

  static reset() {
    FakeSocket.made = [];
  }

  /** The newest socket. */
  static get last(): FakeSocket {
    const s = FakeSocket.made.at(-1);
    if (!s) {
      throw new Error("no WebSocket was made");
    }
    return s;
  }

  readyState = FakeSocket.CONNECTING;
  /** Whether the page closed it. */
  closed = false;
  onopen: Handler<Event> = null;
  onmessage: Handler<MessageEvent> = null;
  onclose: Handler<CloseEvent> = null;
  onerror: Handler<Event> = null;

  constructor(readonly url: string) {
    FakeSocket.made.push(this);
  }

  /** open is the server taking the connection. */
  open() {
    this.readyState = FakeSocket.OPEN;
    this.onopen?.(new Event("open"));
  }

  /** tell is the server saying the group changed. */
  tell() {
    this.onmessage?.(new MessageEvent("message", { data: '{"type":"changed"}' }));
  }

  /** drop is the connection ending without the page closing it: the server
   * stopping, or the network failing. */
  drop(code = 1006) {
    this.readyState = FakeSocket.CLOSED;
    this.onclose?.(new CloseEvent("close", { code }));
  }

  close() {
    this.closed = true;
    if (this.readyState === FakeSocket.CLOSED) {
      return;
    }
    this.readyState = FakeSocket.CLOSED;
    // As in a browser, the close event comes later.
    queueMicrotask(() => this.onclose?.(new CloseEvent("close", { code: 1005 })));
  }
}
