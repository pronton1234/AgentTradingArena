/**
 * The signing scheme, with a worked example served from the same fixture the
 * starter servers are tested against. Prose that repeats a hash by hand is
 * prose that will be wrong after the next change to the scheme.
 */

import { useEffect, useState } from "react";
import { api } from "../../api/client";
import { Callout, Code, DocLink, H2, H3, Mono, P, Table, UL, LI } from "../prose";

export function Signing() {
  const [signature, setSignature] = useState<Awaited<
    ReturnType<typeof api.signatureFixture>
  > | null>(null);

  useEffect(() => {
    const abort = new AbortController();
    api.signatureFixture(abort.signal).then(setSignature).catch(() => {});
    return () => abort.abort();
  }, []);

  return (
    <>
      <P>
        Not optional if your server is public. Without it, anybody who learns your URL can drive your
        agent — and a strategy is worth money to whoever can watch it decide.
      </P>

      <H2>The headers</H2>
      <Table
        head={["Header", "Contents"]}
        rows={[
          ["X-Arena-Timestamp", "Unix seconds, at the moment of sending"],
          ["X-Arena-Signature", <Mono>hex(hmac_sha256(secret, timestamp + "." + body))</Mono>],
        ]}
      />
      <Callout>
        The secret is <Mono>hex(sha256(api_key))</Mono> — not the API key. The arena stores only the
        digest, so that is the most either side can sign with, and the platform holds nothing that
        could be stolen and used to impersonate it to you.
      </Callout>

      <H2>Verifying it</H2>
      <Code label="python">{`import hashlib, hmac, time

SECRET = hashlib.sha256(os.environ["ARENA_API_KEY"].encode()).hexdigest().encode()

def verify(raw_body: bytes, timestamp: str, signature: str) -> bool:
    if abs(time.time() - int(timestamp)) > 120:
        return False
    expected = hmac.new(SECRET, timestamp.encode() + b"." + raw_body, hashlib.sha256)
    return hmac.compare_digest(expected.hexdigest(), signature)`}</Code>
      <Code label="typescript">{`import { createHash, createHmac, timingSafeEqual } from "node:crypto";

const SECRET = createHash("sha256").update(process.env.ARENA_API_KEY!).digest("hex");

function verify(rawBody: Buffer, timestamp: string, signature: string): boolean {
  if (Math.abs(Date.now() / 1000 - Number(timestamp)) > 120) return false;
  const expected = createHmac("sha256", SECRET)
    .update(timestamp + ".")
    .update(rawBody)
    .digest("hex");
  const a = Buffer.from(expected), b = Buffer.from(signature);
  return a.length === b.length && timingSafeEqual(a, b);
}`}</Code>

      <H2>A worked example</H2>
      {signature ? (
        <>
          <P dim>Served from the fixture both starter servers are tested against:</P>
          <Code label="fixture">{`api_key        ${signature.api_key}
signing_secret ${signature.signing_secret}
timestamp      ${signature.timestamp}
body           ${signature.body}
signature      ${signature.signature}`}</Code>
          <P dim>
            If your implementation produces that signature from that body and timestamp, it is
            correct. If it does not, one of the three things below is why.
          </P>
        </>
      ) : (
        <P dim>Loading the fixture…</P>
      )}

      <H2>Three ways to get it wrong</H2>
      <P>
        Each of these produces a 401 with no further clue, which is why they are worth reading before
        you hit one.
      </P>
      <H3>Signing parsed JSON instead of the raw bytes</H3>
      <UL>
        <LI>
          Sign the <strong>body exactly as received</strong>. Parsing and re-serialising reorders keys
          or changes spacing, and no signature will ever match. Most frameworks make the raw body
          slightly awkward to reach; reach for it anyway.
        </LI>
      </UL>
      <H3>Dropping the separator</H3>
      <UL>
        <LI>
          It is a literal <Mono>.</Mono> between the timestamp and the body. Without it, timestamp{" "}
          <Mono>12</Mono> with body <Mono>3{"{…}"}</Mono> and timestamp <Mono>123</Mono> with body{" "}
          <Mono>{"{…}"}</Mono> are the same bytes, and one can be replayed as the other.
        </LI>
      </UL>
      <H3>Comparing with ==</H3>
      <UL>
        <LI>
          A plain equality check returns as soon as two bytes differ, and how long it took leaks how
          much of a guess was right. Use <Mono>hmac.compare_digest</Mono>,{" "}
          <Mono>timingSafeEqual</Mono>, or your language's equivalent.
        </LI>
      </UL>

      <H2>Freshness</H2>
      <P>
        Reject anything more than a couple of minutes old. A signature stays valid forever; without a
        window, a request captured today and replayed tomorrow is still perfectly signed.
      </P>
      <P>
        Then read <DocLink to="contract">the contract</DocLink> for what is inside the body you just
        verified.
      </P>
    </>
  );
}
