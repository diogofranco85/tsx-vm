package vm_test

import "testing"

// The lines are what pino writes for the same calls (without pid/hostname,
// which this logger omits), with a fixed clock.
func TestLoggerPinoStyle(t *testing.T) {
	expect(t, `
import { createLogger } from "tsv:logger"
const log = createLogger({ level: "debug", clock: () => 1700000000000 })
log.info({ userId: 1 }, "login")
log.info("plain")
log.trace({ no: 1 }, "hidden")
log.debug({ a: [1, 2], o: { k: true } }, "nested")
const c = log.child({ reqId: "r1" })
c.warn({ a: 1 }, "w")
c.child({ step: 2 }).error({}, "deeper")
c.fatal("only msg")
log.error(new RangeError("boom"), "failed")
log.error(new Error("no msg given"))
console.log(log.level, log.isLevelEnabled("trace"), log.isLevelEnabled("warn"))
const quiet = createLogger({ level: "silent", clock: () => 1 })
quiet.fatal("never")
try { createLogger({ level: "loud" }) } catch (e) { console.log(e.message) }
`, `{"level":30,"time":1700000000000,"msg":"login","userId":1}
{"level":30,"time":1700000000000,"msg":"plain"}
{"level":20,"time":1700000000000,"msg":"nested","a":[1,2],"o":{"k":true}}
{"level":40,"time":1700000000000,"msg":"w","reqId":"r1","a":1}
{"level":50,"time":1700000000000,"msg":"deeper","reqId":"r1","step":2}
{"level":60,"time":1700000000000,"msg":"only msg","reqId":"r1"}
{"level":50,"time":1700000000000,"msg":"failed","err":{"type":"RangeError","message":"boom","stack":""}}
{"level":50,"time":1700000000000,"msg":"no msg given","err":{"type":"Error","message":"no msg given","stack":""}}
debug false true
Unknown level: "loud". Use trace, debug, info, warn, error, fatal or silent.
`)
}

func TestLoggerWritesThroughAnInjectedSinkAndClock(t *testing.T) {
	expect(t, `
import { createLogger } from "tsv:logger"
const lines: string[] = []
let now = 5
const log = createLogger({ clock: () => now, write: (line: string) => { lines.push(line) } })
log.info({ i: 1 }, "a")
now = 9
log.warn({ i: 2 }, "b")
log.debug("below the default level")
console.log(lines)
`, `[ '{"level":30,"time":5,"msg":"a","i":1}', '{"level":40,"time":9,"msg":"b","i":2}' ]
`)
}

func TestLoggerDefaultClockIsDateNow(t *testing.T) {
	expect(t, `
import { createLogger } from "tsv:logger"
const lines: string[] = []
createLogger({ write: (line: string) => { lines.push(line) } }).info("x")
console.log(lines[0].startsWith("{\"level\":30,\"time\":"), lines[0].endsWith(",\"msg\":\"x\"}"))
`, "true true\n")
}

func TestLoggerNonObjectFirstArgumentStaysValidJSON(t *testing.T) {
	expect(t, `
import { createLogger } from "tsv:logger"
const log = createLogger({ clock: () => 1 })
log.warn(123, "num")
log.warn(true, "bool")
log.warn(null, "nullobj")
log.info([1, 2], "arr")
log.info({ b: Buffer.from("hi") }, "buf")
`, `{"level":40,"time":1,"msg":"num"}
{"level":40,"time":1,"msg":"bool"}
{"level":40,"time":1,"msg":"nullobj"}
{"level":30,"time":1,"msg":"arr"}
{"level":30,"time":1,"msg":"buf","b":{"type":"Buffer","data":[104,105]}}
`)
}
