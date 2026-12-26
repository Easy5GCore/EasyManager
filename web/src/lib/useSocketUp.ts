import { useEffect, useState } from "react";
import { socket } from "./ws";

/** useSocketUp is true while the live WebSocket is connected; pages fall back to refetching every 5 s when it is not. */
export function useSocketUp(): boolean {
  const [up, setUp] = useState(socket.state === "up");
  useEffect(() => {
    setUp(socket.state === "up");
    const off = socket.onState((s) => setUp(s === "up"));
    return () => void off();
  }, []);
  return up;
}
