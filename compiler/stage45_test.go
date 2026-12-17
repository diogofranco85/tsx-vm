package compiler

import "testing"

const chan45 = `import { Channel, ChannelReader } from "tsv:flow"
`

func TestStage45Directions(t *testing.T) {
	cases := []struct{ src, want string }{
		{chan45 + `function f(r: ChannelReader<number>): void { r.close() }`,
			`a.tsv:2:48: property 'close' does not exist on class 'ChannelReader<number>'`},
		{chan45 + `function f(ch: Channel<number>): void { ch.reader.send(1) }`,
			`a.tsv:2:51: property 'send' does not exist on class 'ChannelReader<number>'`},
		{chan45 + `function f(ch: Channel<number>): void { ch.writer.receive() }`,
			`a.tsv:2:51: property 'receive' does not exist on class 'ChannelWriter<number>'`},
	}
	for _, c := range cases {
		if got := checkOrParse(t, c.src); got != c.want {
			t.Errorf("%s\n  got  %s\n  want %s", c.src, got, c.want)
		}
	}
}
