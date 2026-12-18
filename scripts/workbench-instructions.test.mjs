import { strict as assert } from "node:assert";
import test from "node:test";
import {
  designerInstructions,
  directorInstructions,
  productLeadInstructions,
} from "../examples/workbench/agent-instructions.mjs";

test("review feedback returns to the product lead without giving the designer ownership", () => {
  const routing = "Route assignments by product.";
  const director = directorInstructions(routing);
  const lead = productLeadInstructions({
    responsibility: "Coordinate design reviews.",
    connector: "demo",
    index: "index-doc",
    designs: "designs-doc",
    decisions: "decisions-doc",
    reviews: "reviews-doc",
  });
  const designer = designerInstructions();
  assert.ok(director.includes(routing));
  for (const value of ["yunxiao_read_demo", "figma_demo", "index-doc", "designs-doc", "decisions-doc", "reviews-doc"]) {
    assert.ok(lead.includes(value));
  }
  for (const role of [director, lead]) {
    assert.match(role, /in_review.*done.*--status in_progress/);
  }
  assert.doesNotMatch(designer, /--status in_progress|yunxiao_propose_update/);
  assert.match(designer, /figma_create_flow/);
  assert.match(designer, /product_review/);
  for (const role of [director, lead, designer]) {
    assert.doesNotMatch(role, /undefined|[0-9a-f]{8}-[0-9a-f-]{27}/i);
  }
});
