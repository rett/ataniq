- A managed desk that disconnects during a start loses its authority as soon
  as the control reader observes the disconnect. Disconnecting also cancels
  an in-flight stop or brake-stop. If the daemon cannot prove the stop, it
  records an uncertain receipt with reason `stop-unproven` under the
  submitted command ID.
