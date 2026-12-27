-- A made-up Pi Roam session store: the main conversation, a sub-agent (23) and
-- a sub-agent forked from the main conversation (31).
CREATE TABLE "pi.harness.durable:conversations" (
    id INTEGER PRIMARY KEY,
    owner_conversation_id INTEGER NOT NULL,
    owner_task_id INTEGER NOT NULL,
    record TEXT NOT NULL,
    "record$v" INTEGER NOT NULL,
    "$v" INTEGER NOT NULL
);

CREATE TABLE "pi.harness.durable:entries" (
    id INTEGER PRIMARY KEY,
    conversation_id INTEGER NOT NULL,
    commit_seq INTEGER NOT NULL,
    record TEXT NOT NULL,
    "record$v" INTEGER NOT NULL,
    "$v" INTEGER NOT NULL
);

INSERT INTO "pi.harness.durable:conversations" VALUES
(1, 0, 0, '{"id":1}', 1, 1),
(23, 1, 22, '{"id":23,"owner":{"conversationId":1,"taskId":22}}', 1, 1),
(31, 1, 30, '{"id":31,"parent":{"conversationId":1,"at":28},"owner":{"conversationId":1,"taskId":30}}', 1, 1);

INSERT INTO "pi.harness.durable:entries" VALUES
(2, 1, 1, '{"id":2,"conversationId":1,"kind":"pi.harness.input","model":[{"role":"user","content":[{"type":"text","text":"<sender kind=\"person\" person=\"p1\" name=\"Alex\"/>"},{"type":"text","text":"Why does the harvest total come out one short?"}],"timestamp":1798000002000}],"data":{"author":{"kind":"person","person":"p1","name":"Alex"}}}', 1, 1),
(3, 1, 2, '{"id":3,"conversationId":1,"kind":"pi.system","model":[{"role":"system","content":"","sections":{"machine":"<machine>\nTools run on This device, in /Users/alex/work/orchard.\n</machine>"},"timestamp":1798000003000}]}', 1, 1),
(4, 1, 3, '{"id":4,"conversationId":1,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"thinking","thinking":"The loop bound looks wrong."},{"type":"text","text":"The loop stops before the last crate. I will fix the bound and run the tests."},{"type":"toolCall","id":"call-1","name":"codemode","arguments":{"code":"const src = await tools.read({ path: \"harvest.go\" });\nawait tools.edit({ path: \"harvest.go\", edits: [{ oldText: \"i < n-1\", newText: \"i < n\" }] });\nreturn await tools.bash({ command: \"go test ./...\" });"}}],"provider":"01920000-0000-7000-8000-0000000000aa","model":"example-model-1","usage":{"input":120,"output":40,"cacheRead":0,"cacheWrite":0,"totalTokens":160},"stopReason":"toolUse","timestamp":1798000004000}]}', 1, 1),
(5, 1, 4, '{"id":5,"conversationId":1,"kind":"pi.tool-result","model":[{"role":"toolResult","toolCallId":"call-1","toolName":"codemode","content":[{"type":"text","text":"Script completed\nok  \torchard\t0.2s"}],"isError":false,"details":{"calls":[{"id":"c1","name":"read","args":"{\"path\":\"harvest.go\"}","status":"ok","durationMs":3},{"id":"c2","name":"edit","args":"{\"path\":\"harvest.go\",\"edits\":[{\"oldText\":\"i < n-1\",\"newText\":\"i < n\"}]}","status":"ok","durationMs":4},{"id":"c3","name":"bash","args":"{\"command\":\"go test ./...\"}","status":"ok","durationMs":210}]},"timestamp":1798000005000}]}', 1, 1),
(6, 1, 5, '{"id":6,"conversationId":1,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"The last crate was skipped by the loop bound; the tests pass now."}],"provider":"01920000-0000-7000-8000-0000000000aa","model":"example-model-1","usage":{"input":120,"output":40,"cacheRead":0,"cacheWrite":0,"totalTokens":160},"stopReason":"stop","timestamp":1798000006000}]}', 1, 1),
(24, 23, 6, '{"id":24,"conversationId":23,"kind":"pi.harness.input","model":[{"role":"user","content":[{"type":"text","text":"<sender kind=\"conversation\" conversation=\"1\" name=\"main\"/>"},{"type":"text","text":"Count the crates in the packing list"}],"timestamp":1798000024000}],"data":{"author":{"kind":"conversation","conversation":"1","name":"main","main":true}}}', 1, 1),
(25, 23, 7, '{"id":25,"conversationId":23,"kind":"pi.system","model":[{"role":"system","content":"","sections":{"machine":"<machine>\nTools run on This device, in /Users/alex/work/orchard.\n</machine>"},"timestamp":1798000025000}]}', 1, 1),
(26, 23, 8, '{"id":26,"conversationId":23,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"The packing list has 48 crates."}],"provider":"01920000-0000-7000-8000-0000000000aa","model":"example-model-1","usage":{"input":120,"output":40,"cacheRead":0,"cacheWrite":0,"totalTokens":160},"stopReason":"stop","timestamp":1798000026000}]}', 1, 1),
(27, 1, 9, '{"id":27,"conversationId":1,"kind":"pi.harness.input","model":[{"role":"user","content":[{"type":"text","text":"<sender kind=\"subagent\" conversation=\"23\" name=\"counter\" outcome=\"answered\"/>"},{"type":"text","text":"The packing list has 48 crates."}],"timestamp":1798000027000}],"data":{"author":{"kind":"subagent","conversation":"23","name":"counter","outcome":"answered"}}}', 1, 1),
(28, 1, 10, '{"id":28,"conversationId":1,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"The list and the total agree at 48."}],"provider":"01920000-0000-7000-8000-0000000000aa","model":"example-model-1","usage":{"input":120,"output":40,"cacheRead":0,"cacheWrite":0,"totalTokens":160},"stopReason":"stop","timestamp":1798000028000}]}', 1, 1),
(32, 31, 11, '{"id":32,"conversationId":31,"kind":"pi.harness.input","model":[{"role":"user","content":[{"type":"text","text":"<sender kind=\"conversation\" conversation=\"1\" name=\"main\"/>"},{"type":"text","text":"Check the same total for the cider press"}],"timestamp":1798000032000}],"data":{"author":{"kind":"conversation","conversation":"1","name":"main","main":true}}}', 1, 1),
(33, 31, 12, '{"id":33,"conversationId":31,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"The cider press total is right."}],"provider":"01920000-0000-7000-8000-0000000000aa","model":"example-model-1","usage":{"input":120,"output":40,"cacheRead":0,"cacheWrite":0,"totalTokens":160},"stopReason":"stop","timestamp":1798000033000}]}', 1, 1),
(40, 1, 13, '{"id":40,"conversationId":1,"kind":"pi.compaction","model":[{"role":"user","content":[{"type":"text","text":"The conversation history before this point was compacted into the following summary:\n\n<summary>\nThe harvest total was one short because of a loop bound; fixed and tested.\n</summary>"}],"timestamp":1798000040000}],"data":{"reason":"manual"}}', 1, 1),
(41, 1, 14, '{"id":41,"conversationId":1,"kind":"pi.harness.input","model":[{"role":"user","content":[{"type":"text","text":"<sender kind=\"person\" person=\"p1\" name=\"Alex\"/>"},{"type":"text","text":"Thanks, ship it"}],"timestamp":1798000041000}],"data":{"author":{"kind":"person","person":"p1","name":"Alex"}}}', 1, 1),
(42, 1, 15, '{"id":42,"conversationId":1,"kind":"pi.assistant","model":[{"role":"assistant","content":[{"type":"text","text":"The fix is on the branch."}],"provider":"01920000-0000-7000-8000-0000000000aa","model":"example-model-1","usage":{"input":120,"output":40,"cacheRead":0,"cacheWrite":0,"totalTokens":160},"stopReason":"stop","timestamp":1798000042000}]}', 1, 1);
