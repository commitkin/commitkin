require "minitest/autorun"
require_relative "../lib/order"

class OrderTest < Minitest::Test
  def test_successful_response
    assert_equal 200, Order.new("A123").export.fetch(:status)
  end
end
