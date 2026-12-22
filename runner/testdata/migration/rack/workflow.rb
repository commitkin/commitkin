require "json"
require_relative "lib/order"

File.write("/tmp/observations.json", JSON.generate(Order.new("A123").export))
