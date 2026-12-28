Fixed

- The Intendant's survey reads the quoting of label and annotation values in the metrics connector's alerting rules. The text of an annotation can no longer pass for a rule or a rule group, and one that looks like the start of a rule no longer hides the alerting layer. An answer cut inside a value or a rule is reported as not recognized, never read as a shorter list. The server prints names (a group's, an alert's, a label's, an annotation's), file paths and evaluation errors unquoted, so a rule spelled out in one of them is still read (spec 10 §4).
