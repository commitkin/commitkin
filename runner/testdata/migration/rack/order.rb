require "rack"

class Order
  def initialize(id)
    @id = id
  end

  def export
    status, headers, = Rack::Response.new([ "ok" ], 200, { "X-Order-ID" => @id }).finish
    { status: status, order_id: headers.to_h["X-Order-ID"] }
  end
end
