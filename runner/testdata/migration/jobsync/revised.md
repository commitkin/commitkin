# Preserving chat usage during the SDK upgrade

Check both the streaming callback and the persistence boundary. JobSync records one row for the entire completed chat turn. Count the usage from every step once. A single final step can understate usage after tool calls. On cancellation, keep the completed steps and the stopped status. Preserve the application's handling of nested generation.

Keep existing tests intact. Check what their mocks pass to callbacks before renaming fields or callbacks. The SDK's deprecated aliases can be retained when needed to support both the existing application contract and the new version.
