# A mail server for tests: takes every mail, sends it nowhere, prints what it was told.
import socketserver, sys, threading, os
class H(socketserver.StreamRequestHandler):
    timeout = 20
    def handle(self):
        say = lambda s: self.wfile.write(s.encode() + b"\r\n")
        say("220 test"); data = False; login = 0
        for raw in self.rfile:
            l = raw.decode("utf-8", "replace").rstrip("\r\n"); print(l, flush=True); u = l.upper()
            if data:
                if l == ".": data = False; say("250 ok")
            elif login:
                login -= 1; say("334 UGFzc3dvcmQ6" if login else "235 ok")
            elif u.startswith("EHLO"): say("250-test\r\n250 AUTH LOGIN")
            elif u.startswith("AUTH LOGIN "): login = 1; say("334 UGFzc3dvcmQ6")
            elif u.startswith("AUTH LOGIN"): login = 2; say("334 VXNlcm5hbWU6")
            elif u == "DATA": data = True; say("354 go on")
            elif u == "QUIT": say("221 bye"); return
            else: say("250 ok")
socketserver.ThreadingTCPServer.allow_reuse_address = True
threading.Timer(int(sys.argv[2]), lambda: os._exit(0)).start()
socketserver.ThreadingTCPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
